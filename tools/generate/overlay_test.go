// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MIT

package main

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"
)

// overlayBase is a minimal bundle: a discriminated union with one variant.
const overlayBase = `{
  "openapi": "3.0.3",
  "info": {"title": "t", "version": "1"},
  "paths": {},
  "components": {"schemas": {
    "Union": {
      "type": "object",
      "discriminator": {"propertyName": "kind", "mapping": {"a": "#/components/schemas/A"}},
      "oneOf": [{"$ref": "#/components/schemas/A"}],
      "properties": {"kind": {"type": "string"}}
    },
    "A": {"type": "object", "properties": {"kind": {"type": "string"}}}
  }}
}`

const overlayYAML = `
extend:
  Union:
    discriminatorMapping:
      b: B
    oneOf:
      - B
schemas:
  B:
    type: object
    description: The b variant.
    required: [kind]
    properties:
      kind: {type: string}
      mode:
        type: string
        enum: [fast, slow]
      child:
        $ref: '#/components/schemas/C'
  C:
    type: object
    properties:
      n: {type: integer}
`

var testOverlay = OverlayDef{Name: "test-overlay", File: "overlays/test.yaml", Added: "2026-01-01", RemoveWhen: "the spec declares B"}

func overlayDoc(t *testing.T) *openapi3.T {
	t.Helper()
	doc, err := openapi3.NewLoader().LoadFromData([]byte(overlayBase))
	if err != nil {
		t.Fatalf("loading base: %v", err)
	}
	return doc
}

func TestApplyOverlayCreatesAndExtends(t *testing.T) {
	doc := overlayDoc(t)
	names, err := applyOverlay(doc, testOverlay, []byte(overlayYAML))
	if err != nil {
		t.Fatalf("applyOverlay: %v", err)
	}
	if strings.Join(names, ",") != "B,C" {
		t.Fatalf("created = %v, want [B C]", names)
	}
	b := doc.Components.Schemas["B"]
	if b == nil || b.Value == nil {
		t.Fatal("schema B not created")
	}
	if c := b.Value.Properties["child"]; c.Value == nil || c.Value.Properties["n"] == nil {
		t.Errorf("child $ref to a sibling created schema was not resolved: %+v", c)
	}
	union := doc.Components.Schemas["Union"].Value
	if m, ok := union.Discriminator.Mapping["b"]; !ok || m.Ref != "#/components/schemas/B" || m.Value != b.Value {
		t.Errorf("discriminator mapping not extended with a resolved ref: %+v", m)
	}
	if len(union.OneOf) != 2 || union.OneOf[1].Ref != "#/components/schemas/B" || union.OneOf[1].Value != b.Value {
		t.Errorf("oneOf not extended with a resolved ref: %+v", union.OneOf)
	}
	if _, has := union.Discriminator.Mapping["a"]; !has {
		t.Error("existing mapping entry was lost")
	}
}

// The creation description must stay the author's: the pre-release note goes
// on emitted types, because a description is also copied onto every field that
// $refs the schema.
func TestApplyOverlayLeavesDescriptionAlone(t *testing.T) {
	doc := overlayDoc(t)
	if _, err := applyOverlay(doc, testOverlay, []byte(overlayYAML)); err != nil {
		t.Fatal(err)
	}
	if got := doc.Components.Schemas["B"].Value.Description; got != "The b variant." {
		t.Errorf("description = %q", got)
	}
}

// An overlay applied twice, or over a spec that already carries what it
// creates, is the spec having been repaired: it must fail, not shadow.
func TestApplyOverlayTwiceFails(t *testing.T) {
	doc := overlayDoc(t)
	if _, err := applyOverlay(doc, testOverlay, []byte(overlayYAML)); err != nil {
		t.Fatal(err)
	}
	_, err := applyOverlay(doc, testOverlay, []byte(overlayYAML))
	if err == nil || !strings.Contains(err.Error(), "bundle carries this") {
		t.Fatalf("second application: want a 'bundle carries this' failure, got %v", err)
	}
}

func TestApplyOverlayFailsWhenSpecDeclaresCreatedSchema(t *testing.T) {
	doc := overlayDoc(t)
	doc.Components.Schemas["C"] = openapi3.NewSchemaRef("", openapi3.NewObjectSchema())
	_, err := applyOverlay(doc, testOverlay, []byte(overlayYAML))
	if err == nil || !strings.Contains(err.Error(), `already declares schema "C"`) {
		t.Fatalf("got %v", err)
	}
	if _, created := doc.Components.Schemas["B"]; created {
		t.Error("a refused overlay left schema B behind")
	}
}

func TestApplyOverlayFailsWhenAnchorIsGone(t *testing.T) {
	cases := map[string]func(*openapi3.T){
		"union removed": func(d *openapi3.T) { delete(d.Components.Schemas, "Union") },
		"discriminator removed": func(d *openapi3.T) {
			d.Components.Schemas["Union"].Value.Discriminator = nil
		},
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			doc := overlayDoc(t)
			mutate(doc)
			_, err := applyOverlay(doc, testOverlay, []byte(overlayYAML))
			if err == nil || !strings.Contains(err.Error(), "anchor is gone") {
				t.Fatalf("got %v", err)
			}
		})
	}
}

func TestApplyOverlayFailsWhenBundleCarriesTheExtension(t *testing.T) {
	t.Run("mapping", func(t *testing.T) {
		doc := overlayDoc(t)
		doc.Components.Schemas["Union"].Value.Discriminator.Mapping["b"] = openapi3.MappingRef{Ref: "#/components/schemas/A"}
		_, err := applyOverlay(doc, testOverlay, []byte(overlayYAML))
		if err == nil || !strings.Contains(err.Error(), `already maps discriminator value "b"`) {
			t.Fatalf("got %v", err)
		}
	})
	t.Run("oneOf", func(t *testing.T) {
		doc := overlayDoc(t)
		u := doc.Components.Schemas["Union"].Value
		u.OneOf = append(u.OneOf, &openapi3.SchemaRef{Ref: "#/components/schemas/B"})
		// The creation is not what trips here: drop B from the overlay's schemas.
		yml := strings.Replace(overlayYAML, "schemas:\n  B:", "schemas:\n  B2:", 1)
		yml = strings.Replace(yml, "      b: B\n", "      b2: B2\n", 1)
		_, err := applyOverlay(doc, testOverlay, []byte(yml))
		if err == nil || !strings.Contains(err.Error(), `already lists "B" in oneOf`) {
			t.Fatalf("got %v", err)
		}
	})
}

func TestApplyOverlayRejectsUnresolvedRefAndBadInput(t *testing.T) {
	cases := map[string]struct{ yml, want string }{
		"dangling ref":                 {"schemas:\n  X:\n    type: object\n    properties:\n      p:\n        $ref: '#/components/schemas/Nope'\n", `references "#/components/schemas/Nope"`},
		"unknown key":                  {"schemas:\n  X: {type: object}\nsurprise: 1\n", "surprise"},
		"empty":                        {"{}\n", "neither schemas nor extend"},
		"mapping to undeclared schema": {"extend:\n  Union:\n    discriminatorMapping:\n      z: Missing\n", "which the spec does not declare"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := applyOverlay(overlayDoc(t), testOverlay, []byte(tc.yml))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("want error containing %q, got %v", tc.want, err)
			}
		})
	}
}

func TestApplyOverlaysReadsFilesAndRejectsConfigAimedAtOverlaySchemas(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(root+"/tools/generate/overlays", 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(root+"/tools/generate/overlays/test.yaml", []byte(overlayYAML), 0o644); err != nil {
		t.Fatal(err)
	}
	spec := SpecDef{File: "x", Overlays: []OverlayDef{testOverlay}}

	created, err := applyOverlays(overlayDoc(t), root, spec)
	if err != nil {
		t.Fatal(err)
	}
	if created["B"] != "test-overlay" || created["C"] != "test-overlay" {
		t.Errorf("created = %v", created)
	}

	for field, mutate := range map[string]func(*SpecDef){
		"schemaPatches": func(s *SpecDef) {
			s.SchemaPatches = map[string]map[string]json.RawMessage{"B": {"p": json.RawMessage(`{}`)}}
		},
		"enumAdditions":              func(s *SpecDef) { s.EnumAdditions = map[string][]string{"B": {"x"}} },
		"propertyRenames":            func(s *SpecDef) { s.PropertyRenames = map[string]map[string]string{"C": {"a": "b"}} },
		"schemaPatchesRequireAbsent": func(s *SpecDef) { s.SchemaPatchesRequireAbsent = []string{"B.mode"} },
	} {
		t.Run(field, func(t *testing.T) {
			s := spec
			mutate(&s)
			_, err := applyOverlays(overlayDoc(t), root, s)
			if err == nil || !strings.Contains(err.Error(), field) || !strings.Contains(err.Error(), "test-overlay") {
				t.Fatalf("got %v", err)
			}
		})
	}

	t.Run("missing file", func(t *testing.T) {
		s := SpecDef{File: "x", Overlays: []OverlayDef{{Name: "gone", File: "overlays/gone.yaml", Added: "d", RemoveWhen: "w"}}}
		if _, err := applyOverlays(overlayDoc(t), root, s); err == nil {
			t.Fatal("a missing overlay file must fail generation")
		}
	})
}

func TestApplyOverlayNotes(t *testing.T) {
	created := map[string]string{"B": "test-overlay"}
	types := []GoType{
		{Name: "B", Comment: "B is a variant."},
		{Name: "BMode", Comment: "BMode is the set of values accepted by B.Mode.", EnumValues: []GoEnumConst{{}}},
		// Same prefix, different owner: must not be touched.
		{Name: "BModeOther", Comment: "BModeOther is the set of values accepted by BOther.Mode.", EnumValues: []GoEnumConst{{}}},
		{Name: "Unrelated", Comment: "Unrelated."},
	}
	if err := applyOverlayNotes(types, created); err != nil {
		t.Fatal(err)
	}
	for _, i := range []int{0, 1} {
		if !strings.Contains(types[i].Comment, "Pre-release") || !strings.Contains(types[i].Comment, `"test-overlay"`) {
			t.Errorf("%s: no note: %q", types[i].Name, types[i].Comment)
		}
	}
	for _, i := range []int{2, 3} {
		if strings.Contains(types[i].Comment, "Pre-release") {
			t.Errorf("%s: noted by mistake: %q", types[i].Name, types[i].Comment)
		}
	}

	// An overlay schema nothing emits is unreachable: fail rather than carry it.
	err := applyOverlayNotes([]GoType{{Name: "Unrelated"}}, created)
	if err == nil || !strings.Contains(err.Error(), "B") {
		t.Fatalf("a created schema that emitted no type must fail, got %v", err)
	}
}

func TestValidateConfigOverlays(t *testing.T) {
	base := SpecDef{File: "f", Package: "p", Overlays: []OverlayDef{testOverlay}}
	if err := validateConfig(Config{Specs: []SpecDef{base}}); err != nil {
		t.Fatalf("valid overlay refused: %v", err)
	}
	for name, mutate := range map[string]func(*SpecDef){
		"no removeWhen": func(s *SpecDef) { s.Overlays = []OverlayDef{{Name: "n", File: "f", Added: "d"}} },
		"no name":       func(s *SpecDef) { s.Overlays = []OverlayDef{{File: "f", Added: "d", RemoveWhen: "w"}} },
		"duplicate":     func(s *SpecDef) { s.Overlays = []OverlayDef{testOverlay, testOverlay} },
	} {
		t.Run(name, func(t *testing.T) {
			s := base
			mutate(&s)
			if err := validateConfig(Config{Specs: []SpecDef{s}}); err == nil {
				t.Fatal("want a config error")
			}
		})
	}
}

// Every configured overlay must apply to the *published* spec, which is what
// the CI fallback generates from. A bundle that has caught up fails here with
// the same "delete the overlay" message generation gives.
func TestConfiguredOverlaysApplyToPublishedSpecs(t *testing.T) {
	data, err := os.ReadFile("config.json")
	if err != nil {
		t.Fatal(err)
	}
	var cfg Config
	if err := json.Unmarshal(data, &cfg); err != nil {
		t.Fatal(err)
	}
	for _, spec := range cfg.Specs {
		if len(spec.Overlays) == 0 {
			continue
		}
		doc, err := loadSpec("../../"+cfg.SpecDir+"/"+spec.SpecFile, nil)
		if err != nil {
			t.Fatalf("%s: %v", spec.File, err)
		}
		created, err := applyOverlays(doc, "../..", spec)
		if err != nil {
			t.Errorf("%s: %v", spec.File, err)
		}
		if len(created) == 0 {
			t.Errorf("%s: overlays created no schemas", spec.File)
		}
	}
}
