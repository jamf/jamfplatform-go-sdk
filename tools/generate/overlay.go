// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MIT

package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/getkin/kin-openapi/openapi3"
	"gopkg.in/yaml.v3"
)

// OverlayDef names one spec overlay: a change to a spec that is published
// upstream (or about to be) but not yet in a GitOps bundle. The change itself
// lives in File; everything here is provenance, and deliberately neutral —
// the repository is public and the source of an overlay is not.
type OverlayDef struct {
	Name       string `json:"name"`       // unique within the spec; quoted in the godoc of everything the overlay produces
	File       string `json:"file"`       // path relative to tools/generate
	Added      string `json:"added"`      // YYYY-MM-DD the overlay was introduced
	RemoveWhen string `json:"removeWhen"` // the bundle condition that retires it
}

// overlayFile is the on-disk shape of an overlay. Structured rather than a
// text diff on purpose: a diff is anchored to the source spec's line numbers
// and indentation, and the bundle's copy of the same spec differs in both.
type overlayFile struct {
	// Schemas are whole component schemas the overlay creates.
	Schemas map[string]any `yaml:"schemas"`
	// Extend adds variants to a union that already exists in the bundle.
	Extend map[string]overlayExtension `yaml:"extend"`
}

type overlayExtension struct {
	// DiscriminatorMapping maps a discriminator value to a schema name.
	DiscriminatorMapping map[string]string `yaml:"discriminatorMapping"`
	// OneOf lists schema names appended to the schema's oneOf.
	OneOf []string `yaml:"oneOf"`
}

const overlaySchemaPrefix = "#/components/schemas/"

// overlayNote is appended to the godoc of every type generated from a schema an
// overlay creates, by applyOverlayNotes. It is applied to the emitted types,
// not written into the schema description: a description also becomes the
// comment of every field that $refs the schema, which would repeat the note on
// each one.
func overlayNote(name string) string {
	return fmt.Sprintf("Pre-release: declared by the SDK's %q spec overlay and not yet in any published spec. "+
		"Its shape may change before the spec carries it, and it is exempt from the SDK's compatibility promise until then.", name)
}

// applyOverlays applies spec.Overlays to doc, in memory. It runs on both the
// testing/ path and the api/ fallback, ahead of every other pass, and its
// output is never written to testing/ or to api/*.json — the published specs
// stay the bundle's, which is what lets the "bundle now carries this" check
// fire in CI as well as locally.
//
// Self-expiring, the same contract as schemaCreations: an overlay fails
// generation when the spec already declares anything it creates or extends
// with, and when what it extends no longer exists. A failure here is the spec
// being repaired — delete the overlay and its config entry.
func applyOverlays(doc *openapi3.T, root string, spec SpecDef) (map[string]string, error) {
	if doc == nil || len(spec.Overlays) == 0 {
		return nil, nil
	}
	created := make(map[string]string) // schema name -> overlay name
	for _, def := range spec.Overlays {
		path := filepath.Join(root, "tools", "generate", def.File)
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("overlay %q: %w", def.Name, err)
		}
		names, err := applyOverlay(doc, def, data)
		if err != nil {
			return nil, err
		}
		for _, n := range names {
			created[n] = def.Name
		}
	}
	if err := assertConfigIgnoresOverlaySchemas(spec, created); err != nil {
		return nil, err
	}
	return created, nil
}

// applyOverlayNotes appends the pre-release note to every emitted type an
// overlay produced: the type of each created schema, and the enum type
// generated from one of its properties. Returns an error when a created schema
// emitted no type, which means the overlay is unreachable from any whitelisted
// operation and is dead weight.
func applyOverlayNotes(types []GoType, created map[string]string) error {
	if len(created) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(created))
	for i := range types {
		owner := ""
		if _, ok := created[types[i].Name]; ok {
			owner = types[i].Name
		} else if len(types[i].EnumValues) > 0 {
			// A property enum's comment names its owner exactly:
			// "<Enum> is the set of values accepted by <Schema>.<Property>."
			for name := range created {
				if strings.HasPrefix(types[i].Comment, types[i].Name+" is the set of values accepted by "+name+".") {
					owner = name
					break
				}
			}
		}
		if owner == "" {
			continue
		}
		seen[owner] = true
		if types[i].Comment != "" {
			types[i].Comment += "\n// "
		}
		types[i].Comment += strings.Join(docParagraphs(overlayNote(created[owner]), typeDocWidth), "\n// ")
	}
	var dead []string
	for _, name := range sortedKeys(created) {
		if !seen[name] {
			dead = append(dead, name)
		}
	}
	if len(dead) > 0 {
		return fmt.Errorf("overlay creates schemas no whitelisted operation reaches: %s", strings.Join(dead, ", "))
	}
	return nil
}

// applyOverlay applies one overlay's bytes and returns the schema names it
// created. Split from applyOverlays so tests need no files.
func applyOverlay(doc *openapi3.T, def OverlayDef, data []byte) ([]string, error) {
	var of overlayFile
	dec := yaml.NewDecoder(strings.NewReader(string(data)))
	dec.KnownFields(true)
	if err := dec.Decode(&of); err != nil {
		return nil, fmt.Errorf("overlay %q: parsing %s: %w", def.Name, def.File, err)
	}
	if len(of.Schemas) == 0 && len(of.Extend) == 0 {
		return nil, fmt.Errorf("overlay %q: %s declares neither schemas nor extend", def.Name, def.File)
	}
	if doc.Components == nil {
		return nil, fmt.Errorf("overlay %q: spec has no components", def.Name)
	}
	if doc.Components.Schemas == nil {
		doc.Components.Schemas = openapi3.Schemas{}
	}
	schemas := doc.Components.Schemas

	// Creations first: refuse before mutating anything, so a failed overlay
	// leaves the document as it found it.
	names := sortedKeys(of.Schemas)
	for _, name := range names {
		if _, exists := schemas[name]; exists {
			return nil, fmt.Errorf("overlay %q: the spec already declares schema %q — the bundle carries this; delete the overlay and its config entry", def.Name, name)
		}
	}
	for _, target := range sortedKeys(of.Extend) {
		ext := of.Extend[target]
		ref, ok := schemas[target]
		if !ok || ref == nil || ref.Value == nil {
			return nil, fmt.Errorf("overlay %q: extends schema %q, which the spec no longer declares — the anchor is gone; rework or delete the overlay", def.Name, target)
		}
		if len(ext.DiscriminatorMapping) > 0 {
			if ref.Value.Discriminator == nil {
				return nil, fmt.Errorf("overlay %q: extends the discriminator of %q, which has none — the anchor is gone; rework or delete the overlay", def.Name, target)
			}
			for _, key := range sortedKeys(ext.DiscriminatorMapping) {
				if _, has := ref.Value.Discriminator.Mapping[key]; has {
					return nil, fmt.Errorf("overlay %q: %q already maps discriminator value %q — the bundle carries this; delete the overlay and its config entry", def.Name, target, key)
				}
			}
		}
		for _, name := range ext.OneOf {
			want := overlaySchemaPrefix + name
			for _, v := range ref.Value.OneOf {
				if v != nil && v.Ref == want {
					return nil, fmt.Errorf("overlay %q: %q already lists %q in oneOf — the bundle carries this; delete the overlay and its config entry", def.Name, target, name)
				}
			}
		}
	}

	for _, name := range names {
		generic, ok := yamlMapsToJSON(of.Schemas[name]).(map[string]any)
		if !ok {
			return nil, fmt.Errorf("overlay %q: schema %q is not an object", def.Name, name)
		}
		raw, err := json.Marshal(generic)
		if err != nil {
			return nil, fmt.Errorf("overlay %q: schema %q: %w", def.Name, name, err)
		}
		sub, err := parsePatchSchema(raw)
		if err != nil {
			return nil, fmt.Errorf("overlay %q: schema %q: %w", def.Name, name, err)
		}
		schemas[name] = sub
	}
	// A created schema may $ref another created one or a bundle schema, so refs
	// resolve only once every name is present. An unresolved one is a typo or a
	// bundle schema that has gone, and would otherwise surface as an untyped
	// field far downstream.
	for _, name := range names {
		resolvePatchRefs(schemas[name], doc)
		if bad := firstUnresolvedRef(schemas[name].Value, map[*openapi3.Schema]bool{}); bad != "" {
			return nil, fmt.Errorf("overlay %q: schema %q references %q, which the spec does not declare", def.Name, name, bad)
		}
	}

	for _, target := range sortedKeys(of.Extend) {
		ext := of.Extend[target]
		parent := schemas[target].Value
		for _, key := range sortedKeys(ext.DiscriminatorMapping) {
			name := ext.DiscriminatorMapping[key]
			child, ok := schemas[name]
			if !ok {
				return nil, fmt.Errorf("overlay %q: discriminator value %q maps to %q, which the spec does not declare", def.Name, key, name)
			}
			if parent.Discriminator.Mapping == nil {
				parent.Discriminator.Mapping = map[string]openapi3.MappingRef{}
			}
			parent.Discriminator.Mapping[key] = openapi3.MappingRef{Ref: overlaySchemaPrefix + name, Value: child.Value}
		}
		for _, name := range ext.OneOf {
			child, ok := schemas[name]
			if !ok {
				return nil, fmt.Errorf("overlay %q: oneOf entry %q is not a schema the spec declares", def.Name, name)
			}
			parent.OneOf = append(parent.OneOf, &openapi3.SchemaRef{Ref: overlaySchemaPrefix + name, Value: child.Value})
		}
	}
	return names, nil
}

// firstUnresolvedRef returns the first $ref under s that has no resolved
// Value, or "". Cycles are cut by the visited set.
func firstUnresolvedRef(s *openapi3.Schema, seen map[*openapi3.Schema]bool) string {
	if s == nil || seen[s] {
		return ""
	}
	seen[s] = true
	check := func(r *openapi3.SchemaRef) string {
		if r == nil {
			return ""
		}
		if r.Value == nil {
			if r.Ref != "" {
				return r.Ref
			}
			return ""
		}
		return firstUnresolvedRef(r.Value, seen)
	}
	for _, k := range sortedKeys(s.Properties) {
		if bad := check(s.Properties[k]); bad != "" {
			return bad
		}
	}
	if bad := check(s.Items); bad != "" {
		return bad
	}
	if bad := check(s.AdditionalProperties.Schema); bad != "" {
		return bad
	}
	for _, group := range []openapi3.SchemaRefs{s.AllOf, s.OneOf, s.AnyOf} {
		for _, r := range group {
			if bad := check(r); bad != "" {
				return bad
			}
		}
	}
	return ""
}

// assertConfigIgnoresOverlaySchemas refuses a config pass aimed at a schema an
// overlay creates. Those passes run on the testing/ path only — api/ already
// carries their output — while the overlay is applied on both, so a patch
// aimed at an overlay schema would apply on one path and not the other and the
// two would generate different code. Put the correction in the overlay.
func assertConfigIgnoresOverlaySchemas(spec SpecDef, created map[string]string) error {
	if len(created) == 0 {
		return nil
	}
	check := func(key, field string) error {
		schema, _, _ := strings.Cut(key, ".")
		if by, ok := created[schema]; ok {
			return fmt.Errorf("%s[%q] targets a schema created by overlay %q — config passes run on the testing/ path only, so the overlay would diverge between testing/ and the api/ fallback; put the correction in the overlay file", field, key, by)
		}
		return nil
	}
	for _, c := range []struct {
		field string
		keys  []string
	}{
		{"schemaCreations", sortedKeys(spec.SchemaCreations)},
		{"schemaRenames", sortedKeys(spec.SchemaRenames)},
		{"schemaAdditions", sortedKeys(spec.SchemaAdditions)},
		{"enumAdditions", sortedKeys(spec.EnumAdditions)},
		{"schemaPatches", sortedKeys(spec.SchemaPatches)},
		{"propertyRenames", sortedKeys(spec.PropertyRenames)},
		{"propertyRemovals", sortedKeys(spec.PropertyRemovals)},
		{"schemaPatchesRequireAbsent", spec.SchemaPatchesRequireAbsent},
	} {
		for _, k := range c.keys {
			if err := check(k, c.field); err != nil {
				return err
			}
		}
	}
	return nil
}
