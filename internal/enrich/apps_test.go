package enrich

import (
	"testing"

	"github.com/adnek-com/adnek/internal/event"
)

func TestExceptionFingerprint(t *testing.T) {
	a := ExceptionFingerprint("StateError", "#0      pay (package:shop/pay.dart:42:7)\n#1      main (package:shop/main.dart:9:3)\n")
	// Other line numbers, frame indices, addresses and blank lines: the same group.
	b := ExceptionFingerprint(" StateError ", "\n#3 pay (package:shop/pay.dart:57:1) 0x7fff5fbff8a0\n\n#4   main (package:shop/main.dart:12:3)")
	if len(a) != 16 || a != b {
		t.Errorf("fingerprints %q and %q differ", a, b)
	}
	if c := ExceptionFingerprint("StateError", "#0 checkout (package:shop/pay.dart:42:7)"); c == a {
		t.Error("another place, same group")
	}
	if c := ExceptionFingerprint("RangeError", "#0      pay (package:shop/pay.dart:42:7)\n#1      main (package:shop/main.dart:9:3)"); c == a {
		t.Error("another type, same group")
	}
	// Header lines do not count; a non-symbolic Dart frame counts by its virt offset and symbol, not abs.
	aot := func(pid, abs, virt string) string {
		return "*** *** ***\npid: " + pid + ", tid: 1, name 1.ui\nbuild_id: 'ab12'\nisolate_dso_base: " + abs + "000\n" +
			"#00 abs " + abs + "1f43 virt " + virt + " _kDartIsolateSnapshotInstructions+0x1cdf43"
	}
	if ExceptionFingerprint("E", aot("12", "7b2c6e", "23ef43")) != ExceptionFingerprint("E", aot("345", "6a0000", "23ef43")) {
		t.Error("Dart AOT launches group apart")
	}
	if ExceptionFingerprint("E", aot("12", "7b2c6e", "23ef43")) == ExceptionFingerprint("E", aot("12", "7b2c6e", "24ef43")) {
		t.Error("another virt offset, same group")
	}
	// Only the first five frames count.
	five := "f1\nf2\nf3\nf4\nf5\n"
	if ExceptionFingerprint("E", five+"f6") != ExceptionFingerprint("E", five+"other") {
		t.Error("frames after the fifth changed the group")
	}
}

func TestEnrichApp(t *testing.T) {
	e, err := New("")
	if err != nil {
		t.Fatal(err)
	}
	ev := e.Enrich(event.Raw{Type: event.TypeException, Name: "StateError", URL: "app://com.example.shop/checkout",
		UserAgent: "adnek-flutter/0.1.0 (iOS 18.1; iPhone15,2) com.example.shop/2.4.1", Stack: "#0 pay (pay.dart:1:1)",
		Props: map[string]string{"message": "x", "fatal": "1"}, SDK: "flutter/0.1.0",
		App: &event.App{Version: "2.4.1", Build: "412", Platform: "ios", OS: "iOS", OSVersion: "18.1", Device: "iPhone15,2", DeviceType: "mobile", NetworkType: "cellular"}})
	if ev.AppVersion != "2.4.1" || ev.AppBuild != "412" || ev.Platform != "ios" || ev.OS != "iOS" || ev.OSVersion != "18.1" ||
		ev.DeviceModel != "iPhone15,2" || ev.DeviceType != "mobile" || ev.NetworkType != "cellular" || ev.SDK != "flutter/0.1.0" || ev.Browser != "" || ev.BrowserVersion != "" {
		t.Errorf("app context not applied: %+v", ev)
	}
	if ev.Host != "com.example.shop" || ev.Path != "/checkout" || ev.Stack == "" || ev.Props["fingerprint"] != ExceptionFingerprint("StateError", ev.Stack) {
		t.Errorf("exception row: host %q path %q props %v", ev.Host, ev.Path, ev.Props)
	}
}
