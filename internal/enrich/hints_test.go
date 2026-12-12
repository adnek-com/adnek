package enrich

import (
	"testing"

	"github.com/adnek-com/adnek/internal/event"
)

// Real user agents and Client Hints (headers as sent; high-entropy values as getHighEntropyValues returns them).
func TestHints(t *testing.T) {
	e, err := New("")
	if err != nil {
		t.Fatal(err)
	}
	const (
		chromeWin = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
		chromeMac = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
		chromeAnd = "Mozilla/5.0 (Linux; Android 10; K) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Mobile Safari/537.36"
		firefox   = "Mozilla/5.0 (Windows NT 10.0; Win64; x64; rv:133.0) Gecko/20100101 Firefox/133.0"
		samsung   = "Mozilla/5.0 (Linux; Android 14; SM-S918B) AppleWebKit/537.36 (KHTML, like Gecko) SamsungBrowser/25.0 Chrome/121.0.0.0 Mobile Safari/537.36"
		edgeWin   = chromeWin + " Edg/131.0.0.0"
	)
	brands := func(kv ...string) []event.Brand {
		var bs []event.Brand
		for i := 0; i < len(kv); i += 2 {
			bs = append(bs, event.Brand{Brand: kv[i], Version: kv[i+1]})
		}
		return bs
	}
	type dev struct{ os, osv, model, browser, bv string }
	for _, tc := range []struct {
		name string
		ua   string
		h    *event.Hints
		want dev
	}{
		{"Chrome on Windows 11", chromeWin, &event.Hints{Platform: "Windows", PlatformVersion: "15.0.0",
			Brands: brands("Google Chrome", "131", "Chromium", "131", "Not_A Brand", "24")}, dev{"Windows", "11", "", "Chrome", "131"}},
		{"Edge on Windows 10", edgeWin, &event.Hints{Platform: "Windows", PlatformVersion: "10.0.0",
			Brands: brands("Microsoft Edge", "131", "Chromium", "131", "Not_A Brand", "24")}, dev{"Windows", "10", "", "Edge", "131"}},
		{"Windows 8.1 keeps the UA's version", "Mozilla/5.0 (Windows NT 6.3; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/109.0.0.0 Safari/537.36",
			&event.Hints{Platform: "Windows", PlatformVersion: "0.3.0"}, dev{"Windows", "8.1", "", "Chrome", "109"}},
		{"Brave on macOS Sequoia (low-entropy brands only)", chromeMac, &event.Hints{Platform: "macOS", PlatformVersion: "15.1.1",
			Brands: brands("Brave", "131", "Chromium", "131", "Not_A Brand", "24")}, dev{"Mac OS X", "15.1.1", "Mac", "Brave", "131"}},
		{"Opera with a full version list", chromeMac, &event.Hints{Platform: "macOS",
			FullVersionList: brands("Chromium", "130.0.6723.70", "Opera", "115.0.5322.68", "Not?A_Brand", "99.0.0.0")}, dev{"Mac OS X", "10.15.7", "Mac", "Opera", "115"}},
		{"Chrome on Android: version and model", chromeAnd, &event.Hints{Platform: "Android", PlatformVersion: "14.0.0", Model: "Pixel 8",
			Brands: brands("Google Chrome", "131", "Chromium", "131", "Not_A Brand", "24")}, dev{"Android", "14", "Pixel 8", "Chrome Mobile", "131"}},
		{"reduced Android UA without high-entropy hints", chromeAnd, &event.Hints{Platform: "Android"}, dev{"Android", "10", "", "Chrome Mobile", "131"}},
		{"Samsung Internet keeps its UA brand and model", samsung, &event.Hints{Platform: "Android",
			Brands: brands("Samsung Internet", "25.0", "Chromium", "121", "Not A(Brand", "99")}, dev{"Android", "14", "SM-S918B", "Samsung Internet", "25"}},
		{"hints of another OS are ignored", firefox, &event.Hints{Platform: "macOS", PlatformVersion: "14.0.0",
			Brands: brands("Brave", "131")}, dev{"Windows", "10", "", "Firefox", "133"}},
		{"no hints (Firefox)", firefox, nil, dev{"Windows", "10", "", "Firefox", "133"}},
	} {
		ev := e.Enrich(event.Raw{UserAgent: tc.ua, Hints: tc.h})
		if got := (dev{ev.OS, ev.OSVersion, ev.DeviceModel, ev.Browser, ev.BrowserVersion}); got != tc.want {
			t.Errorf("%s: got %+v, want %+v", tc.name, got, tc.want)
		}
	}
}
