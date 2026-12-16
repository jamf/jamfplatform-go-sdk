//go:build acceptance

// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MIT

package jamfplatform_test

import (
	"context"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/jamf/jamfplatform-go-sdk/jamfplatform"
	"github.com/jamf/jamfplatform-go-sdk/jamfplatform/pro"
	"github.com/jamf/jamfplatform-go-sdk/jamfplatform/proclassic"
)

// TestAcceptance_Classic_UploadFileMobileDeviceApplicationIPA uploads an
// in-house .ipa to a freshly created mobile device application through the
// multipart form of POST /fileuploads/mobiledeviceapplicationsipa/id/{id},
// with FORCE_IPA_UPLOAD=true, and waits for the app's file to reach READY on
// the cloud distribution point.
//
// The flag is what publishes the IPA to the cloud distribution point. Without
// it the upload answers 201, stores the file and fills in the app's metadata,
// but no inventory entry ever appears; on Jamf Cloud the console then shows the
// app "Availability pending" indefinitely. The Classic record is byte-identical
// either way, so the only observable readiness signal is the
// cloud-distribution-point inventory entry whose fileObjectId is the app id —
// and that exists only when a distribution point is configured, so the poll is
// skipped under cdnType NONE.
//
// The part's filename is stored as general.ipa.name and is unique
// tenant-wide, so the test uploads under a per-run name. Set
// JAMFPLATFORM_ACC_CLASSIC_IPA_PATH to a real .ipa; the test skips without it.
func TestAcceptance_Classic_UploadFileMobileDeviceApplicationIPA(t *testing.T) {
	path := os.Getenv("JAMFPLATFORM_ACC_CLASSIC_IPA_PATH")
	if path == "" {
		t.Skip("JAMFPLATFORM_ACC_CLASSIC_IPA_PATH not set")
	}
	c := accClient(t)
	ctx := context.Background()
	pc := proclassic.New(c)

	created, err := pc.CreateMobileDeviceApplicationByID(ctx, "0", &proclassic.MobileDeviceApplication{
		General: &proclassic.MobileDeviceApplicationGeneral{
			Name:     new("sdk-acc-ipa-" + runSuffix()),
			BundleID: new("com.example.sdkipa" + runSuffix()),
			Version:  new("1.0.0"),
		},
	})
	if err != nil {
		t.Fatalf("CreateMobileDeviceApplicationByID: %v", err)
	}
	if created == nil || created.ID == nil {
		t.Fatalf("no ID: %+v", created)
	}
	id := strconv.Itoa(*created.ID)
	cleanupDelete(t, "DeleteMobileDeviceApplicationByID", func() error { return pc.DeleteMobileDeviceApplicationByID(ctx, id) })

	f, err := os.Open(path)
	if err != nil {
		t.Fatalf("open %s: %v", path, err)
	}
	defer func() { _ = f.Close() }()

	filename := "sdk-acc-" + runSuffix() + ".ipa"
	if err := pc.UploadFileByResourceIDTypeID(ctx, "mobiledeviceapplicationsipa", "id", id, filename, f, true); err != nil {
		t.Fatalf("UploadFileByResourceIDTypeID: %v", err)
	}

	got, err := pc.GetMobileDeviceApplicationByID(ctx, id)
	if err != nil {
		t.Fatalf("GetMobileDeviceApplicationByID: %v", err)
	}
	if got.General == nil || got.General.Ipa == nil || got.General.Ipa.Name == nil {
		t.Fatalf("read-back carries no general.ipa.name: %+v", got.General)
	}
	if *got.General.Ipa.Name != filename {
		t.Errorf("general.ipa.name = %q, want %q", *got.General.Ipa.Name, filename)
	}

	// Only a configured cloud distribution point gets an inventory entry. With
	// none (cdnType NONE) the upload is served from Jamf Pro, the console shows
	// no pending state, and there is nothing to wait for.
	pp := pro.New(c)
	cdp, err := pp.GetCloudDistributionPointV1(ctx)
	if err != nil {
		t.Fatalf("GetCloudDistributionPointV1: %v", err)
	}
	if cdp.CdnType == pro.CloudDistributionPointCdnTypeNone {
		t.Logf("no cloud distribution point configured; upload verified, publish not applicable")
		return
	}
	t.Logf("cloud distribution point %s: waiting for app %s to reach READY", cdp.CdnType, id)
	pollCtx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	var status string
	err = jamfplatform.PollUntil(pollCtx, 5*time.Second, func(ctx context.Context) (bool, error) {
		files, err := pp.ListCloudDistributionPointFilesV1(ctx, nil, "")
		if err != nil {
			return false, err
		}
		for _, f := range files {
			if f.Type == pro.CloudDistributionPointInventoryFileInfoTypeMobileDeviceApp && f.FileObjectID == id {
				status = f.Status
				return status != pro.CloudDistributionPointInventoryFileInfoStatusPending, nil
			}
		}
		return false, nil
	})
	if err != nil {
		t.Fatalf("app %s never reached a settled cloud distribution point status (last %q): %v", id, status, err)
	}
	if status != pro.CloudDistributionPointInventoryFileInfoStatusReady {
		t.Fatalf("cloud distribution point status for app %s = %q, want READY", id, status)
	}
}
