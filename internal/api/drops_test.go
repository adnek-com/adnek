package api

import (
	"encoding/json"
	"net/http"
	"testing"
)

func TestSiteDrops(t *testing.T) {
	var asked uint32
	api := newTestAPIWith(t, Options{Drops: func(id uint32) (map[string]int64, error) {
		asked = id
		return map[string]int64{"dnt": 9, "host": 3, "uid_no_consent": 4}, nil
	}})
	resp := api.Get("/api/v1/sites/1/drops", bearer("org1"))
	var got DropsOutput
	if resp.Code != http.StatusOK || json.Unmarshal(resp.Body.Bytes(), &got.Body) != nil || asked != 1 {
		t.Fatalf("%d %s", resp.Code, resp.Body)
	}
	b := got.Body
	if !b.Available || b.Dropped != 12 || len(b.Reasons) != 3 || b.Reasons[0] != (DropCount{"dnt", 9}) || b.Reasons[1] != (DropCount{"uid_no_consent", 4}) {
		t.Errorf("drops = %+v", b)
	}
	if code := api.Get("/api/v1/sites/2/drops", bearer("org1")).Code; code != http.StatusNotFound {
		t.Errorf("foreign site: %d", code)
	}
	off := newTestAPIWith(t, Options{})
	if resp := off.Get("/api/v1/sites/1/drops", bearer("org1")); resp.Code != http.StatusOK || json.Unmarshal(resp.Body.Bytes(), &got.Body) != nil || got.Body.Available {
		t.Errorf("without counts: %d %s", resp.Code, resp.Body)
	}
}
