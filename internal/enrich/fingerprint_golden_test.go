package enrich

import "testing"

// legacyTraces are stacks of formats the per-format parser does not know (Dart, Apple, Kotlin/Native, C++, Rust, plain
// lines): they keep the fingerprint of the first algorithm byte for byte (golden values computed before v2 existed).
var legacyTraces = []struct{ name, typ, stack, want string }{
	{"dart", "StateError", "#0      pay (package:shop/pay.dart:42:7)\n#1      main (package:shop/main.dart:9:3)\n", "19904584e32d208c"},
	{"dart-shifted", " StateError ", "\n#3 pay (package:shop/pay.dart:57:1) 0x7fff5fbff8a0\n\n#4   main (package:shop/main.dart:12:3)", "19904584e32d208c"},
	{"dart-one", "StateError", "#0 checkout (package:shop/pay.dart:42:7)", "20ed07342018d0ca"},
	{"dart-aot", "E", "*** *** ***\npid: 12, tid: 1, name 1.ui\nbuild_id: 'ab12'\nisolate_dso_base: 7b2c6e000\n" +
		"#00 abs 7b2c6e1f43 virt 23ef43 _kDartIsolateSnapshotInstructions+0x1cdf43", "fdf52589738c57c7"},
	{"dart-aot-android", "E", "*** *** *** *** *** *** *** *** *** *** *** *** *** *** *** ***\npid: 1234, tid: 1234, name 1.ui\n" +
		"os: android arch: arm64 comp: yes sim: no\nbuild_id: '0123456789abcdef0123456789abcdef'\n" +
		"isolate_dso_base: 7b2c4a3000, vm_dso_base: 7b2c4a3000\nisolate_instructions: 7b2c4a30001000, vm_instructions: 7b2c4a30000000\n" +
		"    #00 abs 0000007b2c6e1f43 virt 000000000023ef43 _kDartIsolateSnapshotInstructions+0x1cdf43\n" +
		"    #01 abs 0000007b2c6e1a10 virt 000000000023ea10 _kDartIsolateSnapshotInstructions+0x1cda10\n", "5b93fc53143451e7"},
	{"apple", "NSRangeException", "0   MyApp   0x000000019b7f3c2c main + 52\n1   libswiftCore.dylib   0x000000019b7f1a10 Swift.Array.subscript.getter + 12\n" +
		"2   UIKitCore   0x000000019b7f0000 -[UIApplication sendAction:to:from:forEvent:] + 96", "0381682c40eece17"},
	{"apple-symbolicated", "EXC_BAD_ACCESS", "Thread 0 Crashed:\n0   Shop                          0x0000000104a2c000 CheckoutView.pay() (in Shop) (CheckoutView.swift:42)\n" +
		"1   SwiftUI                       0x00000001a1b2c3d4 0x1a1000000 + 12345\n2   libdyld.dylib                 0x00000001b2c3d4e5 start + 4", "a91fdda9e15b28d2"},
	{"kotlin-native", "kotlin.IllegalStateException", "kotlin.IllegalStateException: boom\n" +
		"    at 0   shop.kexe   0x000000010000c4d1   kfun:kotlin.Throwable#<init>(kotlin.String?){} + 97 (/opt/buildAgent/work/kotlin/Throwable.kt:24:37)\n" +
		"    at 1   shop.kexe   0x0000000100009f15   kfun:com.shop#pay(){} + 117 (/src/Pay.kt:12:5)", "08cd59b7dd808edc"},
	{"cpp", "E", "#0 std::vector<int>::at(unsigned long) 0x0000000102345678\n#1 Foo::bar() 0x0000000102345600", "e5d211eca07fb004"},
	{"rust", "panic", "stack backtrace:\n   0: rust_begin_unwind\n             at /rustc/90b35a6239c3d8bdabc530a6a0816f7ff89a0aaf/library/std/src/panicking.rs:597:5\n" +
		"   1: core::panicking::panic_fmt\n             at /rustc/90b35a6239c3d8bdabc530a6a0816f7ff89a0aaf/library/core/src/panicking.rs:72:14\n" +
		"   2: shop::pay\n             at ./src/main.rs:12:5", "3c7e37053c2b75ef"},
	{"plain-lines", "E", "f1\nf2\nf3\nf4\nf5\nf6", "06ece821b06db0d2"},
	{"empty", "StateError", "", "c6473631d1bf0f80"},
}

func TestLegacyFingerprintsPinned(t *testing.T) {
	for _, c := range legacyTraces {
		if got := ExceptionFingerprint(c.typ, c.stack); got != c.want {
			t.Errorf("%s: fingerprint %s, want %s", c.name, got, c.want)
		}
	}
}
