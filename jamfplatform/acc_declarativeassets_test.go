// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MIT

//go:build acceptance

package jamfplatform_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/jamf/jamfplatform-go-sdk/jamfplatform"
	"github.com/jamf/jamfplatform-go-sdk/jamfplatform/declarativeassets"
)

// The Declarative Assets API is mounted at /declarative-assets on the gateway
// (listen_path /api/declarative-assets), NOT at the /declarative-asset-service the
// spec's `servers` names — that one answers the plain-text 404 of a nonsense
// namespace. Wire-verified 2026-12-09 on an environment credential; the spec
// disagreement is reported upstream.
//
// Environment scope only. Errors carry a numeric service code in brackets:
// 1017 asset not found, 1003 asset payload not found, 1004 payload still in use.

// accAssetsUnknownID is a well-formed identifier that exists nowhere.
const accAssetsUnknownID = "000000000000000000000000"

func requireAssetsError(t *testing.T, what string, err error, status int, code string) {
	t.Helper()
	var apiErr *jamfplatform.APIResponseError
	if !errors.As(err, &apiErr) {
		t.Fatalf("%s: error = %v, want an API error %d [%s]", what, err, status, code)
	}
	if !apiErr.HasStatus(status) || !strings.Contains(err.Error(), "["+code+"]") {
		t.Errorf("%s: status %d, error %q, want %d [%s]", what, apiErr.StatusCode, err.Error(), status, code)
	}
}

// TestAcceptance_DeclarativeAssets_Lifecycle walks every write: an external-URL
// payload, an asset over it, the reads, the in-use refusal and the deletes. Both
// resources are removed whatever happens, and the list is re-checked at the end.
func TestAcceptance_DeclarativeAssets_Lifecycle(t *testing.T) {
	d := declarativeassets.New(accEnvClient(t))
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	name := fmt.Sprintf("sdk-acc-asset-%d", time.Now().UnixNano())
	fileName := "sdk-acc.txt"
	payload, err := d.CreateAssetPayload(ctx, &declarativeassets.CreateAssetPayloadRequest{
		ExternalURLAssetPayloadRequest: &declarativeassets.ExternalURLAssetPayloadRequest{
			ExternalURL:         "https://example.com/sdk-acc.txt",
			ExternalContentType: "text/plain",
			Checksum:            "43779da2f209e92a4bf0302e345e27f2f96d9c708e76e3c02cfd0b355c22741b",
			ExternalFileName:    &fileName,
		},
	})
	if err != nil {
		t.Fatalf("CreateAssetPayload: %v", err)
	}
	payloadGone := false
	t.Cleanup(func() {
		if !payloadGone {
			_ = d.DeleteAssetPayload(context.Background(), payload.ID)
		}
	})
	if payload.ID == "" || payload.Href != "/v1/asset-payloads/"+payload.ID {
		t.Errorf("payload = %+v, want an id and href /v1/asset-payloads/{id}", payload)
	}

	asset, err := d.CreateAsset(ctx, &declarativeassets.CreateAssetRequest{
		AssetPayloadID: payload.ID,
		Type:           declarativeassets.SupportedAssetDeclarationTypeComAppleAssetData,
		Name:           name,
	})
	if err != nil {
		t.Fatalf("CreateAsset: %v", err)
	}
	assetGone := false
	t.Cleanup(func() {
		if !assetGone {
			_ = d.DeleteAsset(context.Background(), asset.ID)
		}
	})
	if asset.ID == "" || asset.DeclarationIdentifier != asset.ID || asset.Href != "/v1/assets/"+asset.ID {
		t.Errorf("asset = %+v, want declarationIdentifier == id and href /v1/assets/{id}", asset)
	}

	got, err := d.GetAsset(ctx, asset.ID)
	if err != nil {
		t.Fatalf("GetAsset: %v", err)
	}
	if got.ID != asset.ID || got.Name != name || got.BlueprintDeclarationIdentifier != asset.DeclarationIdentifier {
		t.Errorf("GetAsset = %+v, want id %s, name %q, declaration identifier %s", got, asset.ID, name, asset.DeclarationIdentifier)
	}
	if got.ExternalURL == nil || *got.ExternalURL != "https://example.com/sdk-acc.txt" {
		t.Errorf("GetAsset externalUrl = %v, want the payload's URL", got.ExternalURL)
	}

	listed, err := d.ListAssets(ctx, name)
	if err != nil {
		t.Fatalf("ListAssets(name): %v", err)
	}
	if len(listed) != 1 || listed[0].ID != asset.ID {
		t.Errorf("ListAssets(%q) = %d assets, want exactly the one created", name, len(listed))
	}

	// A payload an asset references cannot be deleted.
	requireAssetsError(t, "DeleteAssetPayload while referenced", d.DeleteAssetPayload(ctx, payload.ID), http.StatusConflict, "1004")

	if err := d.DeleteAsset(ctx, asset.ID); err != nil {
		t.Fatalf("DeleteAsset: %v", err)
	}
	assetGone = true
	if err := d.DeleteAssetPayload(ctx, payload.ID); err != nil {
		t.Fatalf("DeleteAssetPayload: %v", err)
	}
	payloadGone = true

	_, err = d.GetAsset(ctx, asset.ID)
	requireAssetsError(t, "GetAsset after delete", err, http.StatusNotFound, "1017")
	listed, err = d.ListAssets(ctx, name)
	if err != nil {
		t.Fatalf("ListAssets after delete: %v", err)
	}
	if len(listed) != 0 {
		t.Errorf("ListAssets(%q) after delete = %d assets, want none", name, len(listed))
	}
}

// TestAcceptance_DeclarativeAssets_UnknownIDs pins the refusals for identifiers
// that do not exist. Nothing is created.
func TestAcceptance_DeclarativeAssets_UnknownIDs(t *testing.T) {
	d := declarativeassets.New(accEnvClient(t))
	ctx := context.Background()

	if _, err := d.ListAssets(ctx, ""); err != nil { // control: the namespace is routed
		t.Fatalf("control ListAssets: %v", err)
	}
	_, err := d.GetAsset(ctx, accAssetsUnknownID)
	requireAssetsError(t, "GetAsset", err, http.StatusNotFound, "1017")
	requireAssetsError(t, "DeleteAsset", d.DeleteAsset(ctx, accAssetsUnknownID), http.StatusNotFound, "1017")
	requireAssetsError(t, "DeleteAssetPayload", d.DeleteAssetPayload(ctx, accAssetsUnknownID), http.StatusNotFound, "1003")
	_, err = d.CreateAsset(ctx, &declarativeassets.CreateAssetRequest{
		AssetPayloadID: accAssetsUnknownID,
		Type:           declarativeassets.SupportedAssetDeclarationTypeComAppleAssetData,
		Name:           "sdk-acc-never-created",
	})
	requireAssetsError(t, "CreateAsset over an unknown payload", err, http.StatusNotFound, "1003")
}

// TestAcceptance_DeclarativeAssets_InitiateHostedUpload asserts the temporary
// JCDS credentials arrive populated. Issuing them creates nothing durable.
func TestAcceptance_DeclarativeAssets_InitiateHostedUpload(t *testing.T) {
	d := declarativeassets.New(accEnvClient(t))
	creds, err := d.InitiateHostedUpload(context.Background())
	if err != nil {
		t.Fatalf("InitiateHostedUpload: %v", err)
	}
	if creds.AccessKeyID == "" || creds.SecretAccessKey == "" || creds.SessionToken == "" ||
		creds.BucketName == "" || creds.Path == "" || creds.Region == "" {
		t.Errorf("credentials have empty fields: bucket %q path %q region %q", creds.BucketName, creds.Path, creds.Region)
	}
	if !creds.Expiration.After(time.Now()) {
		t.Errorf("expiration %v is not in the future", creds.Expiration)
	}
}

// TestAcceptance_DeclarativeAssets_HostedUploadLifecycle is the hosted route end
// to end: temporary JCDS credentials, a real upload of a small file to the
// returned bucket and path, a JCDS payload registered for it, an asset over that,
// then the deletes. The object key is path + fileName, as for the Pro JCDS route.
// Both resources are removed whatever happens; the S3 object lives under the
// service's tmp/ prefix, which the service expires, and cannot be deleted with
// these write-only credentials.
func TestAcceptance_DeclarativeAssets_HostedUploadLifecycle(t *testing.T) {
	d := declarativeassets.New(accEnvClient(t))
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()

	creds, err := d.InitiateHostedUpload(ctx)
	if err != nil {
		t.Fatalf("InitiateHostedUpload: %v", err)
	}
	fileName := fmt.Sprintf("sdk-acc-%d.txt", time.Now().UnixNano())
	body := []byte("declarative asset acceptance upload\n")

	client := s3.New(s3.Options{
		Region: creds.Region,
		Credentials: aws.CredentialsProviderFunc(func(context.Context) (aws.Credentials, error) {
			return aws.Credentials{AccessKeyID: creds.AccessKeyID, SecretAccessKey: creds.SecretAccessKey, SessionToken: creds.SessionToken}, nil
		}),
	})
	if _, err := client.PutObject(ctx, &s3.PutObjectInput{
		Bucket:      aws.String(creds.BucketName),
		Key:         aws.String(creds.Path + fileName),
		Body:        bytes.NewReader(body),
		ContentType: aws.String("text/plain"),
	}); err != nil {
		t.Fatalf("S3 PutObject to %s/%s%s: %v", creds.BucketName, creds.Path, fileName, err)
	}

	payload, err := d.CreateAssetPayload(ctx, &declarativeassets.CreateAssetPayloadRequest{
		JcdsAssetPayloadRequest: &declarativeassets.JcdsAssetPayloadRequest{FileName: fileName, ContentType: "text/plain"},
	})
	if err != nil {
		t.Fatalf("CreateAssetPayload (JCDS): %v", err)
	}
	t.Cleanup(func() { _ = d.DeleteAssetPayload(context.Background(), payload.ID) })

	name := fmt.Sprintf("sdk-acc-hosted-%d", time.Now().UnixNano())
	asset, err := d.CreateAsset(ctx, &declarativeassets.CreateAssetRequest{
		AssetPayloadID: payload.ID,
		Type:           declarativeassets.SupportedAssetDeclarationTypeComAppleAssetData,
		Name:           name,
	})
	if err != nil {
		t.Fatalf("CreateAsset: %v", err)
	}
	t.Cleanup(func() { _ = d.DeleteAsset(context.Background(), asset.ID) })

	got, err := d.GetAsset(ctx, asset.ID)
	if err != nil {
		t.Fatalf("GetAsset: %v", err)
	}
	// Freshly registered, the file is still being synced; assert only that the
	// status is a declared one, since the transition is the service's to time.
	if got.FileStatus == nil || !slices.Contains(declarativeassets.FileStatusValues(), *got.FileStatus) {
		t.Errorf("fileStatus = %v, want one of %v", got.FileStatus, declarativeassets.FileStatusValues())
	}
	if got.ContentType == nil || *got.ContentType != "text/plain" {
		t.Errorf("contentType = %v, want text/plain", got.ContentType)
	}
	if got.ExternalURL != nil {
		t.Errorf("externalUrl = %q on a hosted asset, want nil", *got.ExternalURL)
	}

	if err := d.DeleteAsset(ctx, asset.ID); err != nil {
		t.Fatalf("DeleteAsset: %v", err)
	}
	if err := d.DeleteAssetPayload(ctx, payload.ID); err != nil {
		t.Fatalf("DeleteAssetPayload: %v", err)
	}
}
