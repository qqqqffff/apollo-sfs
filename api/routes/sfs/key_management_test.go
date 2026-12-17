package sfs

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/google/uuid"

	"apollo-sfs.com/api/db"
	"apollo-sfs.com/api/routes/middleware"
	"apollo-sfs.com/api/routes/services"
)

func TestPickDrive(t *testing.T) {
	alpha, beta := uuid.New(), uuid.New()
	drives := []db.UserDriveInfo{
		{DriveID: uuid.New(), ServerID: alpha, ServerName: "Alpha", DriveType: "nvme"},
		{DriveID: uuid.New(), ServerID: alpha, ServerName: "Alpha", DriveType: "hdd"},
		{DriveID: uuid.New(), ServerID: beta, ServerName: "Beta", DriveType: "hdd"},
	}
	cases := []struct {
		node, speed string
		wantIdx     int // -1 = error
		wantStatus  int
	}{
		{"alpha", "fast", 0, http.StatusOK},
		{alpha.String(), "standard", 1, http.StatusOK},
		{"Beta", "", 2, http.StatusOK},
		{"", "fast", 0, http.StatusOK},
		{"", "nvme", 0, http.StatusOK},
		{"Alpha", "", -1, http.StatusBadRequest},    // two tiers on Alpha
		{"", "standard", -1, http.StatusBadRequest}, // two hdd drives
		{"Beta", "fast", -1, http.StatusForbidden},  // no fast drive on Beta
		{"Gamma", "", -1, http.StatusForbidden},
		{"Alpha", "warp", -1, http.StatusBadRequest},
	}
	for _, tc := range cases {
		d, status, err := pickDrive(drives, tc.node, tc.speed)
		if tc.wantIdx < 0 {
			if err == nil || status != tc.wantStatus {
				t.Errorf("pickDrive(%q,%q) = %v/%d, want error %d", tc.node, tc.speed, err, status, tc.wantStatus)
			}
			continue
		}
		if err != nil || d.DriveID != drives[tc.wantIdx].DriveID {
			t.Errorf("pickDrive(%q,%q) = %v, %v; want drive %d", tc.node, tc.speed, d, err, tc.wantIdx)
		}
	}
}

// A GET /api-key/info body must be postable straight back: storage_node is
// an object there, and a bare string is also accepted.
func TestStorageNodeRefAcceptsBothShapes(t *testing.T) {
	var s struct {
		Scopes []updateKeyInfoScope `json:"scopes"`
	}
	id := uuid.New()
	body := `{"scopes":[
		{"path_prefix":"a","operations":["read"],"storage_node":{"id":"` + id.String() + `","name":"Alpha"},"speed":"fast"},
		{"path_prefix":"b","operations":["read"],"storage_node":"Beta"},
		{"path_prefix":"c","operations":["read"],"storage_node":null}]}`
	if err := json.Unmarshal([]byte(body), &s); err != nil {
		t.Fatal(err)
	}
	if s.Scopes[0].StorageNode.value != id.String() || s.Scopes[1].StorageNode.value != "Beta" || s.Scopes[2].StorageNode != nil {
		t.Errorf("parsed %+v %+v %+v", s.Scopes[0].StorageNode, s.Scopes[1].StorageNode, s.Scopes[2].StorageNode)
	}
}

func TestUsageKindForRoute(t *testing.T) {
	cases := []struct{ method, path, want string }{
		{"POST", "/api/v1/sfs/buckets/:bucket_id/put", services.UsageWrite},
		{"POST", "/api/v1/sfs/buckets/:bucket_id/move", services.UsageWrite},
		{"POST", "/api/v1/sfs/buckets/:bucket_id/delete", services.UsageDelete},
		{"POST", "/api/v1/sfs/buckets/:bucket_id/get", services.UsageRead},
		{"POST", "/api/v1/sfs/buckets/:bucket_id/head", services.UsageRead},
		{"POST", "/api/v1/sfs/buckets/:bucket_id/list", services.UsageRead},
		{"GET", "/api/v1/sfs/api-key/info", services.UsageRead},
		{"POST", "/api/v1/sfs/api-key/info", services.UsageWrite},
		{"POST", "/api/v1/sfs/api-key/rotate", services.UsageWrite},
	}
	for _, tc := range cases {
		if got := middleware.UsageKindForRoute(tc.method, tc.path); got != tc.want {
			t.Errorf("%s %s = %s, want %s", tc.method, tc.path, got, tc.want)
		}
	}
}
