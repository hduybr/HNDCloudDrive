package drive

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strconv"
	"strings"
)

// Google Cloud storage is the actual logged-in account's total storage quota,
// not the physical NTFS disk that hosts a Windows SUBST alias. For Workspace
// pooled plans, Google can return an organization-wide limit. No limit means
// that Google did not report a finite limit, not that storage is infinite.
type AccountQuota struct {
	AccountID   string
	Email       string
	DisplayName string
	Limit       *int64
	Usage       int64
	DriveUsage  int64
	TrashUsage  int64
}

func parseQuotaNumber(text string, required bool) (int64, error) {
	if text == "" && !required {
		return 0, nil
	}
	if text == "" || len(text) > 20 || strings.Trim(text, "0123456789") != "" {
		return 0, errors.New("invalid Google storage quota")
	}
	n, e := strconv.ParseInt(text, 10, 64)
	if e != nil || n < 0 {
		return 0, errors.New("Google storage quota outside supported range")
	}
	return n, nil
}

// AboutAccount uses Google's v3 /about API with explicit field projection.
// Does not list file names and never modifies Google Drive.
func (c *Client) AboutAccount(ctx context.Context) (AccountQuota, error) {
	var out AccountQuota
	resp, e := c.request(ctx, "/about", url.Values{
		"fields": {"user(permissionId,emailAddress,displayName),storageQuota(limit,usage,usageInDrive,usageInDriveTrash)"},
	})
	if e != nil {
		return out, e
	}
	defer resp.Body.Close()
	var result struct {
		User struct {
			ID          string `json:"permissionId"`
			Email       string `json:"emailAddress"`
			DisplayName string `json:"displayName"`
		} `json:"user"`
		Storage struct {
			Limit   string `json:"limit"`
			Usage   string `json:"usage"`
			InDrive string `json:"usageInDrive"`
			InTrash string `json:"usageInDriveTrash"`
		} `json:"storageQuota"`
	}
	if e = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&result); e != nil {
		return out, errors.New("invalid Google account quota response")
	}
	if !validID(result.User.ID) {
		return out, errors.New("Google account identity unavailable")
	}
	if result.Storage.Limit != "" {
		n, parseErr := parseQuotaNumber(result.Storage.Limit, true)
		if parseErr != nil {
			return out, parseErr
		}
		out.Limit = &n
	}
	if out.Usage, e = parseQuotaNumber(result.Storage.Usage, false); e != nil {
		return AccountQuota{}, e
	}
	if out.DriveUsage, e = parseQuotaNumber(result.Storage.InDrive, false); e != nil {
		return AccountQuota{}, e
	}
	if out.TrashUsage, e = parseQuotaNumber(result.Storage.InTrash, false); e != nil {
		return AccountQuota{}, e
	}
	// usage includes Drive, Gmail and other Google storage products.
	if out.DriveUsage > out.Usage && out.Usage != 0 {
		return AccountQuota{}, fmt.Errorf("Drive storage usage exceeds account total")
	}
	out.AccountID = result.User.ID
	out.Email = result.User.Email
	out.DisplayName = result.User.DisplayName
	return out, nil
}
