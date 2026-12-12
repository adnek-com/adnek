package collector

import (
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/adnek-com/adnek/internal/event"
)

func TestHints(t *testing.T) {
	hdr := func(kv ...string) http.Header {
		h := http.Header{}
		for i := 0; i < len(kv); i += 2 {
			h.Set(kv[i], kv[i+1])
		}
		return h
	}
	edge := []event.Brand{{Brand: "Microsoft Edge", Version: "131"}, {Brand: "Chromium", Version: "131"}, {Brand: "Not_A Brand", Version: "24"}}
	for _, tc := range []struct {
		name string
		body *event.Hints
		h    http.Header
		want *event.Hints
	}{
		{"no hints (Firefox, Safari, plain HTTP)", nil, hdr(), nil},
		{"low-entropy headers of Edge on Windows", nil,
			hdr("Sec-CH-UA", `"Microsoft Edge";v="131", "Chromium";v="131", "Not_A Brand";v="24"`, "Sec-CH-UA-Mobile", "?0", "Sec-CH-UA-Platform", `"Windows"`),
			&event.Hints{Brands: edge, Platform: "Windows"}},
		{"tracker body completes the headers", &event.Hints{PlatformVersion: "15.0.0"},
			hdr("Sec-CH-UA", `"Microsoft Edge";v="131", "Chromium";v="131", "Not_A Brand";v="24"`, "Sec-CH-UA-Platform", `"Windows"`),
			&event.Hints{Brands: edge, Platform: "Windows", PlatformVersion: "15.0.0"}},
		{"delegated high-entropy headers", nil,
			hdr("Sec-CH-UA-Platform", `"Android"`, "Sec-CH-UA-Platform-Version", `"14.0.0"`, "Sec-CH-UA-Model", `"Pixel 8"`,
				"Sec-CH-UA-Full-Version-List", `"Google Chrome";v="131.0.6778.135", "Chromium";v="131.0.6778.135", "Not_A Brand";v="24.0.0.0"`),
			&event.Hints{Platform: "Android", PlatformVersion: "14.0.0", Model: "Pixel 8",
				FullVersionList: []event.Brand{{Brand: "Google Chrome", Version: "131.0.6778.135"}, {Brand: "Chromium", Version: "131.0.6778.135"}, {Brand: "Not_A Brand", Version: "24.0.0.0"}}}},
		{"oversized values dropped", &event.Hints{Model: strings.Repeat("x", 65), Brands: []event.Brand{{Brand: strings.Repeat("b", 65), Version: "1"}}},
			hdr("Sec-CH-UA-Platform", `"Android"`), &event.Hints{Platform: "Android"}},
	} {
		if got := hints(tc.body, tc.h); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: got %+v, want %+v", tc.name, got, tc.want)
		}
	}
	if uaData(`{"platform":"macOS","platformVersion":"15.1.1","fullVersionList":[{"brand":"Brave","version":"131.1.73.97"}]}`).PlatformVersion != "15.1.1" ||
		uaData("not json") != nil || uaData("") != nil {
		t.Error("uaData")
	}
}
