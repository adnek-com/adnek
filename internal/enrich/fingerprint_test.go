package enrich

import (
	"strings"
	"testing"
)

// formatCase is a stack of one format: a variant after a deploy (other line numbers, columns and build hashes) must
// keep the group, a variant with another function must not.
type formatCase struct {
	name, typ, msg  string
	stack           string
	deploy, otherFn string // stack variants
	wantFrames      []string
}

var formatCases = []formatCase{
	{
		name: "chrome", typ: "TypeError", msg: "Cannot read properties of undefined (reading 'id')",
		stack: "TypeError: Cannot read properties of undefined (reading 'id')\n" +
			"    at renderCart (https://shop.example/assets/index-DiwrgTda.js:112:5014)\n" +
			"    at async Object.loadCart [as load] (https://shop.example/assets/cart.3f9a1c2e.js:4:221)\n" +
			"    at HTMLButtonElement.<anonymous> (https://shop.example/assets/index-DiwrgTda.js:118:77)\n" +
			"    at https://cdn.jsdelivr.net/npm/htmx.org@1.9.10/dist/htmx.min.js:1:2345\n" +
			"    at Array.forEach (<anonymous>)",
		deploy: "TypeError: Cannot read properties of undefined (reading 'id')\n" +
			"    at renderCart (https://shop.example/assets/index-B7xQpLmn.js:140:812)\n" +
			"    at async Object.loadCart [as load] (https://shop.example/assets/cart.77ab01ff.js?v=2:4:300)\n" +
			"    at HTMLButtonElement.<anonymous> (https://shop.example/assets/index-B7xQpLmn.js:150:9)",
		otherFn:    "TypeError: x\n    at renderWishlist (https://shop.example/assets/index-DiwrgTda.js:112:5014)",
		wantFrames: []string{"assets/index.js|renderCart", "assets/cart.js|loadCart", "assets/index.js|"},
	},
	{
		name: "node", typ: "Error", msg: "connect ECONNREFUSED",
		stack: "Error: connect ECONNREFUSED\n    at TCPConnectWrap.afterConnect [as oncomplete] (node:net:1555:16)\n" +
			"    at Database.query (/srv/app/node_modules/pg/lib/client.js:526:17)\n" +
			"    at async getUser (file:///srv/app/dist/users.js:12:9)\n" +
			"    at async /srv/app/dist/routes.js:40:5",
		deploy: "Error: connect ECONNREFUSED\n    at TCPConnectWrap.afterConnect [as oncomplete] (node:net:1600:2)\n" +
			"    at Database.query (/srv/app/node_modules/pg/lib/client.js:530:1)\n" +
			"    at async getUser (file:///srv/app/dist/users.js:19:3)\n    at async /srv/app/dist/routes.js:44:5",
		otherFn:    "Error: connect ECONNREFUSED\n    at async getOrder (file:///srv/app/dist/users.js:12:9)",
		wantFrames: []string{"srv/app/dist/users.js|getUser", "srv/app/dist/routes.js|"},
	},
	{
		name: "firefox", typ: "TypeError", msg: "e is undefined",
		stack: "renderCart@https://shop.example/assets/index-DiwrgTda.js:112:5014\n" +
			"async*loadCart@https://shop.example/_next/static/chunks/pages/cart-a1b2c3d4e5f6.js:4:221\n" +
			"@https://shop.example/node_modules/@scope/lib/index.js:1:1\n" +
			"promise callback*boot@https://shop.example/assets/main.js line 2 > eval:1:30\n",
		deploy: "renderCart@https://shop.example/assets/index-Q1w2E3r4.js:9:14\n" +
			"async*loadCart@https://shop.example/_next/static/chunks/pages/cart-ffeeddccbbaa.js:7:1\n" +
			"boot@https://shop.example/assets/main.js line 9 > eval:3:1\n",
		otherFn:    "renderList@https://shop.example/assets/index-DiwrgTda.js:112:5014",
		wantFrames: []string{"assets/index.js|renderCart", "_next/static/chunks/pages/cart.js|loadCart", "assets/main.js|boot"},
	},
	{
		name: "safari", typ: "TypeError", msg: "undefined is not an object (evaluating 'a.id')",
		stack: "renderCart@https://shop.example/assets/app.3f9a1c.js:2:110\nglobal code@https://shop.example/assets/app.3f9a1c.js:9:3\n[native code]",
		deploy: "renderCart@https://shop.example/assets/app.9e8d7c.js:3:4\nglobal code@https://shop.example/assets/app.9e8d7c.js:1:1\n" +
			"[native code]",
		otherFn:    "renderList@https://shop.example/assets/app.3f9a1c.js:2:110",
		wantFrames: []string{"assets/app.js|renderCart", "assets/app.js|"},
	},
	{
		name: "python", typ: "KeyError", msg: "'user_id'",
		stack: "Traceback (most recent call last):\n  File \"/app/shop/db.py\", line 10, in load\n    return rows[0]\n" +
			"IndexError: list index out of range\n\nDuring handling of the above exception, another exception occurred:\n\n" +
			"Traceback (most recent call last):\n" +
			"  File \"/usr/lib/python3.12/site-packages/django/core/handlers/base.py\", line 197, in _get_response\n" +
			"    response = wrapped_callback(request, *callback_args, **callback_kwargs)\n" +
			"  File \"/app/shop/views.py\", line 42, in checkout\n    order = build_order(request)\n" +
			"  File \"/app/shop/orders.py\", line 88, in build_order\n    uid = data['user_id']\nKeyError: 'user_id'",
		deploy: "Traceback (most recent call last):\n" +
			"  File \"/usr/lib/python3.13/site-packages/django/core/handlers/base.py\", line 201, in _get_response\n" +
			"  File \"/srv/release-2/shop/views.py\", line 47, in checkout\n  File \"/srv/release-2/shop/orders.py\", line 90, in build_order\n" +
			"KeyError: 'user_id'",
		otherFn:    "Traceback (most recent call last):\n  File \"/app/shop/orders.py\", line 88, in build_invoice\nKeyError: 'user_id'",
		wantFrames: []string{"orders.py|build_order", "views.py|checkout"},
	},
	{
		name: "go", typ: "panic", msg: "runtime error: invalid memory address or nil pointer dereference",
		stack: "goroutine 42 [running]:\nruntime/debug.Stack()\n\t/usr/local/go/src/runtime/debug/stack.go:26 +0x5e\n" +
			"github.com/acme/shop/internal/http.recoverer.func1()\n\t/build/internal/http/middleware.go:31 +0x6d\n" +
			"panic({0x10a2b40?, 0x1d0f3a0?})\n\t/usr/local/go/src/runtime/panic.go:770 +0x132\n" +
			"github.com/acme/shop/internal/cart.(*Service).Total(0x0, {0xc0001a2000, 0x3})\n\t/build/internal/cart/cart.go:58 +0x1c\n" +
			"github.com/acme/shop/internal/http.(*Server).checkout(0xc000128000, {0x1123456, 0xc0002a0000}, 0xc0001b6000)\n" +
			"\t/build/internal/http/checkout.go:22 +0x8e\nnet/http.HandlerFunc.ServeHTTP(0xc00012a0c0, {0x1123456, 0xc0002a0000}, 0xc0001b6000)\n" +
			"\t/usr/local/go/src/net/http/server.go:2171 +0x29\n\ngoroutine 1 [IO wait]:\nmain.main()\n\t/build/main.go:10 +0x1d",
		deploy: "goroutine 7 [running]:\nruntime/debug.Stack()\n\t/usr/local/go/src/runtime/debug/stack.go:24 +0x5e\n" +
			"github.com/acme/shop/internal/http.recoverer.func2()\n\t/home/ci/shop/internal/http/middleware.go:35 +0x6d\n" +
			"panic({0x10a2b40?, 0x1d0f3a0?})\n\t/usr/local/go/src/runtime/panic.go:785 +0x132\n" +
			"github.com/acme/shop/internal/cart.(*Service).Total(0x0, {0xc0001a2000, 0x3})\n\t/home/ci/shop/internal/cart/cart.go:61 +0x1c\n" +
			"github.com/acme/shop/internal/http.(*Server).checkout(0xc000128000, {0x1123456, 0xc0002a0000}, 0xc0001b6000)\n" +
			"\t/home/ci/shop/internal/http/checkout.go:25 +0x8e\n",
		otherFn: "goroutine 1 [running]:\ngithub.com/acme/shop/internal/cart.(*Service).Add(0x0)\n\t/build/internal/cart/cart.go:58 +0x1c\n",
		wantFrames: []string{"middleware.go|github.com/acme/shop/internal/http.recoverer.func",
			"cart.go|github.com/acme/shop/internal/cart.(*Service).Total", "checkout.go|github.com/acme/shop/internal/http.(*Server).checkout"},
	},
	{
		name: "php", typ: "TypeError", msg: "App\\Cart::total(): Return value must be of type int, null returned",
		stack: "#0 /var/www/releases/20261213101500/src/Cart.php(42): App\\Cart->total()\n" +
			"#1 /var/www/releases/20261213101500/vendor/laravel/framework/src/Illuminate/Pipeline/Pipeline.php(180): {closure:/var/www/x.php:12}()\n" +
			"#2 [internal function]: array_map(Object(Closure), Array)\n" +
			"#3 /var/www/releases/20261213101500/src/Http/CheckoutController.php(17): App\\Http\\CheckoutController->show(Object(Request))\n#4 {main}",
		deploy: "#0 /var/www/releases/20261214090000/src/Cart.php(45): App\\Cart->total()\n" +
			"#1 /var/www/releases/20261214090000/src/Http/CheckoutController.php(19): App\\Http\\CheckoutController->show(Object(Request))\n#2 {main}",
		otherFn:    "#0 /var/www/src/Cart.php(42): App\\Cart->subtotal()\n#1 {main}",
		wantFrames: []string{"Cart.php|App\\Cart->total", "CheckoutController.php|App\\Http\\CheckoutController->show"},
	},
	{
		name: "jvm", typ: "java.lang.IllegalStateException", msg: "order 42 has no lines",
		stack: "java.lang.IllegalStateException: order 42 has no lines\n" +
			"\tat java.base/java.util.Objects.requireNonNull(Objects.java:259)\n" +
			"\tat com.acme.shop.OrderService.lambda$place$0(OrderService.java:88)\n" +
			"\tat com.acme.shop.OrderService$$SpringCGLIB$$0.place(<generated>)\n" +
			"\tat jdk.internal.reflect.GeneratedMethodAccessor12.invoke(Unknown Source)\n" +
			"\tat com.acme.shop.web.CheckoutController.checkout(CheckoutController.kt:31) ~[app.jar:1.4.2]\n" +
			"\t... 12 more\nCaused by: java.sql.SQLException: timeout\n\tat com.acme.shop.Db.query(Db.java:12)\n\t... 3 more",
		deploy: "java.lang.IllegalStateException: order 77 has no lines\n" +
			"\tat java.base/java.util.Objects.requireNonNull(Objects.java:260)\n" +
			"\tat com.acme.shop.OrderService.lambda$place$3(OrderService.java:91)\n" +
			"\tat com.acme.shop.OrderService$$SpringCGLIB$$0.place(<generated>)\n" +
			"\tat jdk.internal.reflect.GeneratedMethodAccessor40.invoke(Unknown Source)\n" +
			"\tat com.acme.shop.web.CheckoutController.checkout(CheckoutController.kt:35) ~[app.jar:1.4.3]\n" +
			"Caused by: java.sql.SQLException: timeout\n\tat com.acme.shop.Db.query(Db.java:14)",
		otherFn:    "java.lang.IllegalStateException: x\n\tat com.acme.shop.OrderService.cancel(OrderService.java:88)\nCaused by: java.sql.SQLException: t",
		wantFrames: []string{"OrderService.java|com.acme.shop.OrderService.lambda$place", "<generated>|com.acme.shop.OrderService$$SpringCGLIB.place", "CheckoutController.kt|com.acme.shop.web.CheckoutController.checkout"},
	},
	{
		name: "dotnet", typ: "System.NullReferenceException", msg: "Object reference not set to an instance of an object.",
		stack: "System.InvalidOperationException: Checkout failed\n ---> System.NullReferenceException: Object reference not set to an instance of an object.\n" +
			"   at Acme.Shop.Pricing.Calculate(Cart cart) in /src/Acme.Shop/Pricing.cs:line 12\n" +
			"   --- End of inner exception stack trace ---\n" +
			"   at Acme.Shop.CartService.<TotalAsync>d__4.MoveNext() in C:\\agent\\_work\\3\\s\\Acme.Shop\\CartService.cs:line 57\n" +
			"--- End of stack trace from previous location ---\n" +
			"   at System.Runtime.CompilerServices.TaskAwaiter.ThrowForNonSuccess(Task task)\n" +
			"   at Acme.Shop.Controllers.CheckoutController.<>c__DisplayClass5_0.<Post>b__0() in C:\\agent\\_work\\3\\s\\Acme.Shop\\Controllers\\CheckoutController.cs:line 33\n" +
			"   at Microsoft.AspNetCore.Mvc.Infrastructure.ActionMethodExecutor.Execute(ObjectMethodExecutor executor)",
		deploy: "System.InvalidOperationException: Checkout failed\n" +
			"   at Acme.Shop.CartService.<TotalAsync>d__7.MoveNext() in /home/runner/work/shop/Acme.Shop/CartService.cs:line 61\n" +
			"   at Acme.Shop.Controllers.CheckoutController.<>c__DisplayClass9_0.<Post>b__2() in /home/runner/work/shop/Acme.Shop/Controllers/CheckoutController.cs:line 35",
		otherFn:    "System.InvalidOperationException: x\n   at Acme.Shop.CartService.Add(Int32 id)",
		wantFrames: []string{"CartService.cs|Acme.Shop.CartService.TotalAsync", "CheckoutController.cs|Acme.Shop.Controllers.CheckoutController.<>c.<Post>b"},
	},
	{
		name: "dotnet-german", typ: "System.Exception", msg: "x",
		stack:      "System.Exception: x\n   bei Acme.Shop.CartService.Add(Int32 id) in C:\\src\\CartService.cs:Zeile 12.",
		deploy:     "System.Exception: x\n   bei Acme.Shop.CartService.Add(Int32 id) in C:\\src\\CartService.cs:Zeile 14.",
		otherFn:    "System.Exception: x\n   bei Acme.Shop.CartService.Remove(Int32 id) in C:\\src\\CartService.cs:Zeile 12.",
		wantFrames: []string{"CartService.cs|Acme.Shop.CartService.Add"},
	},
}

func TestGroupExceptionFormats(t *testing.T) {
	for _, c := range formatCases {
		t.Run(c.name, func(t *testing.T) {
			lines := strings.Split(c.stack, "\n")
			format := detect(lines)
			if format == fmtUnknown {
				t.Fatal("format not detected")
			}
			fs, _ := parse(format, lines)
			var got []string
			for _, f := range fs {
				got = append(got, f.path+"|"+f.fn)
			}
			if strings.Join(got, "\n") != strings.Join(c.wantFrames, "\n") {
				t.Errorf("frames\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(c.wantFrames, "\n"))
			}
			a, g := GroupException(c.typ, c.msg, c.stack)
			if g != GroupingV2 {
				t.Errorf("grouping %q", g)
			}
			if b, _ := GroupException(c.typ, c.msg+" changed 99", c.deploy); b != a {
				t.Errorf("a deploy regrouped: %s vs %s", a, b)
			}
			if d, _ := GroupException(c.typ, c.msg, c.otherFn); d == a {
				t.Error("another function, same group")
			}
			if d, _ := GroupException(c.typ+"X", c.msg, c.stack); d == a {
				t.Error("another type, same group")
			}
		})
	}
}

// TestGroupExceptionGolden pins v2 fingerprints: changing one regroups stored errors, which needs a new grouping version.
func TestGroupExceptionGolden(t *testing.T) {
	want := map[string]string{}
	got := map[string]string{}
	for _, c := range formatCases {
		got[c.name], _ = GroupException(c.typ, c.msg, c.stack)
	}
	for name, fp := range goldenV2 {
		want[name] = fp
	}
	for name, fp := range got {
		if want[name] != fp {
			t.Errorf("%s: fingerprint %s, golden %s", name, fp, want[name])
		}
	}
}

var goldenV2 = map[string]string{
	"chrome": "9bf2d05937d08212", "node": "de9b8f7e9de9f3d0", "firefox": "8ae7b329099a70f2", "safari": "e2b317e9c71d06b7",
	"python": "5e68488ba5cd37a8", "go": "95455532c87f4928", "php": "1ae0bf19acbf1e3d", "jvm": "e7448efe69259362",
	"dotnet": "298f97a143ddbf5f", "dotnet-german": "ad828c5f31892a6d",
}

func TestGroupExceptionLegacyFormats(t *testing.T) {
	for _, c := range legacyTraces {
		if c.stack == "" {
			continue
		}
		fp, g := GroupException(c.typ, "a message", c.stack)
		if fp != c.want || g != "" {
			t.Errorf("%s: %s grouping %q, want the first algorithm's %s", c.name, fp, g, c.want)
		}
	}
}

func TestGroupExceptionRules(t *testing.T) {
	fp := func(typ, msg, stack string) string {
		f, g := GroupException(typ, msg, stack)
		if g != GroupingV2 {
			t.Errorf("%s %q: grouping %q", typ, msg, g)
		}
		return f
	}
	v8 := func(fn string) string {
		return "TypeError: x\n    at " + fn + " (https://shop.example/assets/app.js:1:2)"
	}

	// Network errors: one group per type, wherever they are thrown; chunk-load errors: one group.
	if fp("TypeError", "Failed to fetch", v8("load")) != fp("TypeError", "Failed to fetch (api.shop.example)", v8("save")) ||
		fp("TypeError", "Load failed", "") != fp("TypeError", "NetworkError when attempting to fetch resource.", "") {
		t.Error("network errors split")
	}
	if fp("TypeError", "Failed to fetch", "") == fp("AbortError", "The user aborted a request.", "") {
		t.Error("network errors of two types merged")
	}
	gecko := "load@https://shop.example/assets/app.js:1:2"
	if fp("TypeError", "NetworkError when attempting to fetch resource.", gecko) != fp("TypeError", "Load failed", "") ||
		fp("NetworkError", "A network error occurred.", "") != fp("NetworkError", "Failed to execute 'send'", v8("send")) {
		t.Error("browser network errors split")
	}
	// Only the browsers' own messages of a TypeError, and only browser stacks: backends group normally.
	network := fp("TypeError", "Failed to fetch", "")
	for _, c := range []struct{ typ, msg, stack string }{
		{"TypeError", "Failed to fetch rates", v8("rates")},
		{"TypeError", "Failed to fetch rates", ""},
		{"Error", "Failed to fetch", v8("load")},
		{"TypeError", "Load failed for user 42", ""},
		{"RuntimeError", "Failed to fetch", "Traceback (most recent call last):\n  File \"/srv/app/rates.py\", line 3, in load\nRuntimeError: Failed to fetch"},
		{"TypeError", "Failed to fetch", "Traceback (most recent call last):\n  File \"/srv/app/rates.py\", line 3, in load\nTypeError: Failed to fetch"},
		{"*errors.errorString", "Failed to fetch", "goroutine 1 [running]:\nmain.load()\n\t/srv/app/main.go:12 +0x1d"},
		{"AbortError", "aborted", "#0 /srv/app/src/Rates.php(12): App\\Rates->load()"},
	} {
		if fp(c.typ, c.msg, c.stack) == network || c.typ == "AbortError" && fp(c.typ, c.msg, c.stack) == fp("AbortError", "aborted", "") {
			t.Errorf("%s %q (%.20q) grouped as a browser network error", c.typ, c.msg, c.stack)
		}
	}
	if a, b := fp("TypeError", "Failed to fetch rates", "Traceback (most recent call last):\n  File \"/srv/app/rates.py\", line 3, in load\n"),
		fp("TypeError", "Failed to fetch users", "Traceback (most recent call last):\n  File \"/srv/app/users.py\", line 9, in load\n"); a == b {
		t.Error("backend fetch errors at different places merged")
	}
	chunk := fp("ChunkLoadError", "Loading chunk 712 failed.", v8("a"))
	for _, c := range [][2]string{{"TypeError", "Failed to fetch dynamically imported module: https://x/assets/a-1.js"},
		{"Error", "Loading CSS chunk 9 failed. (/assets/9.css)"}, {"TypeError", "error loading dynamically imported module"},
		{"TypeError", "Importing a module script failed."}} {
		if fp(c[0], c[1], v8("b")) != chunk {
			t.Errorf("%q is no chunk-load error", c[1])
		}
	}

	// No stack, or a non-Error throw: type and normalised message.
	if fp("NonError", "Object with keys: a, b", "") != fp("NonError", "Object with keys: a, b", "\n  \n") ||
		fp("UnhandledRejection", "timeout after 3000 ms", "") != fp("UnhandledRejection", "timeout after 5000 ms", "") ||
		fp("NonError", "a", "") == fp("NonError", "b", "") {
		t.Error("message fallback")
	}

	// Minified code: type, message and the top frame's file name, never its position.
	min := func(js, msg string) string {
		return fp("TypeError", msg, "TypeError: x\n    at e (https://shop.example/assets/"+js+":1:9921)\n    at t (https://shop.example/assets/"+js+":1:1)")
	}
	if min("app.3f9a1c.js", "o is undefined") != min("app.77aa00.js", "o is undefined") || min("app.js", "a") == min("app.js", "b") ||
		min("app.js", "a") == min("vendor.js", "a") {
		t.Error("minified rule")
	}
	if fp("TypeError", "a", v8("renderCart")) != fp("TypeError", "b", v8("renderCart")) {
		t.Error("the message changed a frame-based group")
	}
	lib := "TypeError: x\n    at render (https://shop.example/assets/vendor/react-dom.production.min.js:1:2)"
	if fp("TypeError", "a", lib) == fp("TypeError", "b", lib) {
		t.Error(".min. file not grouped coarsely")
	}
	// An anonymous top frame (a callback) names no function: unrelated errors of one bundle must not merge.
	for _, anon := range []string{"TypeError: x\n    at https://shop.example/assets/app.js:1:2\n    at boot (https://shop.example/assets/app.js:9:9)",
		"@https://shop.example/assets/app.js:1:2\nboot@https://shop.example/assets/app.js:9:9"} {
		if fp("TypeError", "x is undefined", anon) == fp("TypeError", "totally different", anon) {
			t.Errorf("anonymous top frame grouped by its frames: %q", anon)
		}
	}

	// Only library frames: the first ones that are not runtime count; extension and tracker frames never in-app.
	onlyLib := "Error: x\n    at query (/srv/app/node_modules/pg/lib/client.js:1:2)\n    at node:internal/process/task_queues:95:5"
	if fp("Error", "x", onlyLib) == fp("Error", "x", "") {
		t.Error("library frames ignored when no in-app frame exists")
	}
	ext := "Error: x\n    at boom (chrome-extension://abcdef/content.js:1:2)\n    at run (https://shop.example/app.js:1:2)"
	if fp("Error", "x", ext) != fp("Error", "x", "Error: x\n    at run (https://shop.example/app.js:9:9)") {
		t.Error("extension frame counted as in-app")
	}

	// Recursion collapses; only the first five in-app frames count.
	rec := "Error: x\n    at walk (https://s/app.js:1:1)\n    at walk (https://s/app.js:1:1)\n    at main (https://s/app.js:2:2)"
	if fp("Error", "x", rec) != fp("Error", "x", "Error: x\n    at walk (https://s/app.js:1:1)\n    at main (https://s/app.js:2:2)") {
		t.Error("recursion not collapsed")
	}
	five := "Error: x\n    at a1 (https://s/app.js:1:1)\n    at a2 (https://s/app.js:1:1)\n    at a3 (https://s/app.js:1:1)\n" +
		"    at a4 (https://s/app.js:1:1)\n    at a5 (https://s/app.js:1:1)\n"
	if fp("Error", "x", five+"    at a6 (https://s/app.js:1:1)") != fp("Error", "x", five+"    at other (https://s/app.js:1:1)") {
		t.Error("a sixth frame changed the group")
	}

	// V8 headers spanning lines and an eval frame map to the real file.
	multi := "Error: line one\nline two\n    at boot (https://s/app.js:1:1)"
	if fp("Error", "x", multi) != fp("Error", "x", "Error: other\n    at boot (https://s/app.js:5:5)") {
		t.Error("message lines counted as frames")
	}
	// A header that looks like a Gecko frame does not make the stack Gecko.
	mail := "Error: bad mail x@y.z:12\n    at send (https://s/app.js:1:1)\n    at boot (https://s/app.js:2:2)"
	if f := detect(strings.Split(mail, "\n")); f != fmtV8 {
		t.Errorf("header like a Gecko frame: format %d, want V8", f)
	}
	if fp("Error", "x", mail) != fp("Error", "x", "Error: y\n    at send (https://s/app.js:5:5)\n    at boot (https://s/app.js:6:6)") {
		t.Error("the header counted as a frame")
	}
	eval := "Error: x\n    at eval (eval at boot (https://s/app.js:1:2), <anonymous>:1:1)"
	if f := parseV8(strings.Split(eval, "\n")); len(f) != 1 || f[0].path != "app.js" || f[0].fn != "eval" {
		t.Errorf("eval frame %+v", f)
	}
	// Frames of a cause (appended by the tracker) do not count.
	if fp("Error", "x", v8("a")+"\nCaused by: Error: y\n    at b (https://s/app.js:1:2)") != fp("Error", "x", v8("a")) {
		t.Error("cause frames counted")
	}
}

func TestJSPath(t *testing.T) {
	for in, want := range map[string]string{
		"assets/app.3f9a1c.js":                    "assets/app.js",
		"assets/index-DiwrgTda.js":                "assets/index.js",
		"chunk-ABCD1234.js":                       "chunk.js",
		"vendor/react-dom.production.min.js":      "vendor/react-dom.production.min.js",
		"static/js/4521.js":                       "static/js/<n>.js",
		"static/js/4521.8e2f1c.chunk.js":          "static/js/<n>.chunk.js",
		"releases/v1.2.3/app.js":                  "releases/<v>/app.js",
		"_next/static/aB3dEfGhIjKlMnOpQrStU/x.js": "_next/static/<v>/x.js",
		"build/0a1b2c3d/app.js":                   "build/<v>/app.js",
		"src/ProductList.tsx":                     "src/ProductList.tsx",
		"lib/jquery-3.6.0.min.js":                 "lib/jquery.min.js",
	} {
		if got := jsPath(in); got != want {
			t.Errorf("jsPath(%q) = %q, want %q", in, got, want)
		}
	}
	// Build hashes of real bundlers go, real names stay.
	for in, want := range map[string]string{
		// Vite / Rollup: base64url hashes, which may hold - and _.
		"index-DiwrgTda.js": "index.js", "index-B_x9Lk2a.js": "index.js", "index-Cq3-ab_Z.js": "index.js",
		"index-D-3PCk2a.js": "index.js", "index--bcdefg1.js": "index.js", "vendor-react-BkXq2mZs.js": "vendor-react.js",
		"Home-Ck_9xQz1.js": "Home.js", "_plugin-vue_export-helper-DlAUqK2U.js": "_plugin-vue_export-helper.js",
		"index.es-DtB2s9aQ.js": "index.es.js", "index.3f9a1c2b.js": "index.js", // Vite 2
		// esbuild (Angular, Remix, tsup): 8 characters of base32.
		"chunk-ABCD1234.js": "chunk.js", "chunk-KDTZLVQC.js": "chunk.js", "main-5XQ6WJ7N.js": "main.js",
		"polyfills-2Z5Q3XGR.js": "polyfills.js", "styles-5INURTSO.css": "styles.css",
		// webpack, Create React App, Vue CLI.
		"main.8e2f1c3a.js": "main.js", "main.8e2f1c3a.chunk.js": "main.chunk.js", "2.8e2f1c3a.chunk.js": "<n>.chunk.js",
		"runtime~main.8e2f1c3a.js": "runtime~main.js", "vendors~main.0a1b2c3d4e5f6a7b8c9d.js": "vendors~main.js",
		"chunk-vendors.4f5a6b7c.js": "chunk-vendors.js", "bundle.js": "bundle.js",
		"vendors-node_modules_react-dom_index_js.js": "vendors-node_modules_react-dom_index_js.js",
		"src_pages_Home_tsx.chunk.js":                "src_pages_Home_tsx.chunk.js", "app-UserProfile-Card.js": "app-UserProfile-Card.js",
		// Next.js.
		"webpack-59c5c889f52620d6.js": "webpack.js", "framework-2c79e2a64abdb08b.js": "framework.js",
		"main-app-1a2b3c4d5e6f7a8b.js": "main-app.js", "_app-9a8b7c6d5e4f3a2b.js": "_app.js", "[slug]-c67a75d1b6f99dc8.js": "[slug].js",
		"117-1a2b3c4d5e6f7a8b.js": "<n>.js", "_buildManifest.js": "_buildManifest.js",
		// Parcel.
		"index.a1b2c3d4.js": "index.js", "src.6f7e8d9c.js": "src.js",
		// Real names.
		"react-dom.production.min.js": "react-dom.production.min.js", "my_module.js": "my_module.js",
		"vendor-react.js": "vendor-react.js", "chunk-vendors.js": "chunk-vendors.js", "order-Overview.js": "order-Overview.js",
		"bootstrap.bundle.min.js": "bootstrap.bundle.min.js", "react-dom_client.js": "react-dom_client.js",
		"angular-route.js": "angular-route.js", "jquery-3.6.0.min.js": "jquery.min.js",
	} {
		if got := jsPath("assets/" + in); got != "assets/"+want {
			t.Errorf("jsPath(%q) = %q, want assets/%s", in, got, want)
		}
	}
	for in, want := range map[string]string{
		"webpack://shop/./src/cart.ts":                              "src/cart.ts",
		"http://localhost:5173/@fs/home/me/shop/src/cart.ts?t=1702": "home/me/shop/src/cart.ts",
		"https://shop.example/assets/app.js#x":                      "assets/app.js",
	} {
		if got := jsFrame("f", in).path; got != want {
			t.Errorf("jsFrame path %q = %q, want %q", in, got, want)
		}
	}
	for in, want := range map[string]string{
		"async Object.loadCart [as load]": "loadCart", "new Cart": "Cart", "promise callback*boot": "boot",
		"Object.<anonymous>": "", "global code": "", "foo/<": "", "?": "", "a.b.c": "c",
	} {
		if got := jsFunction(in); got != want {
			t.Errorf("jsFunction(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestNormalizeMessage(t *testing.T) {
	for in, want := range map[string]string{
		"Cannot read properties of undefined (reading 'id')":        "Cannot read properties of undefined (reading 'id')",
		"user 'Anna Smith' not found":                               "user <str> not found",
		"mail to a.b@shop.example failed after 3 tries":             "mail to <email> failed after <n> tries",
		"GET https://api.shop.example/v1/users/42?x=1 returned 503": "GET <url> returned <n>",
		"order 0b6a4a52-3f2d-4c1e-9a7b-1f2e3d4c5b6a missing":        "order <uuid> missing",
		"connect 10.0.0.12:5432 refused":                            "connect <ip>:<n> refused",
		"bad pointer 0x7fff5fbff8a0 and token deadbeef12":           "bad pointer <hex> and token <hex>",
		"word deadbeefcafe stays":                                   "word deadbeefcafe stays",
		"due 2026-12-13T10:15:00Z or 2026-12-14":                    "due <date> or <date>",
		"utf8 and es2015 stay, 3.5 goes":                            "utf8 and es2015 stay, <n> goes",
		"  many   spaces\n here ":                                   "many spaces here",
		`expected "a b" got ` + "`x.y`":                             `expected <str> got ` + "`x.y`",
	} {
		if got := NormalizeMessage(in); got != want {
			t.Errorf("NormalizeMessage(%q) = %q, want %q", in, got, want)
		}
	}
	if n := len(NormalizeMessage(strings.Repeat("ab ", 400))); n != 512 {
		t.Errorf("not cut: %d bytes", n)
	}
}
