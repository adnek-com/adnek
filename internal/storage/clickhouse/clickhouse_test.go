package clickhouse

import (
	"context"
	"reflect"
	"strings"
	"testing"
	"unicode"

	"github.com/adnek-com/adnek/internal/event"
)

// snake converts a Go field name to its column name: OrgID→org_id, UTMSource→utm_source, AIAgent→ai_agent.
func snake(s string) string {
	r := []rune(s)
	var b strings.Builder
	for i, c := range r {
		if i > 0 && unicode.IsUpper(c) && (unicode.IsLower(r[i-1]) || i+1 < len(r) && unicode.IsLower(r[i+1])) {
			b.WriteByte('_')
		}
		b.WriteRune(unicode.ToLower(c))
	}
	return b.String()
}

// TestRowMatchesColumns sets every event.Event field to a distinct value and checks it lands in the
// column of the same name. Fails when a field is added to event.Event but not to the insert (or the order drifts).
func TestRowMatchesColumns(t *testing.T) {
	rename := map[string]string{"timestamp": "ts"}

	var e event.Event
	v := reflect.ValueOf(&e).Elem()
	want := map[string]any{} // column → value
	for i := range v.NumField() {
		f := v.Field(i)
		switch f.Kind() {
		case reflect.String:
			f.SetString("s" + string(rune('A'+i)))
		case reflect.Uint32, reflect.Uint64:
			f.SetUint(uint64(i + 1))
		case reflect.Float64:
			f.SetFloat(float64(i) + 0.5)
		case reflect.Bool:
			f.SetBool(true)
		case reflect.Map:
			f.Set(reflect.ValueOf(map[string]string{"k": "v"}))
		case reflect.Array: // uuid.UUID
			f.Index(0).SetUint(uint64(i))
		case reflect.Struct: // time.Time: zero value is fine, it is the only struct field
		case reflect.Pointer: // Ecommerce: its totals go to the revenue*, order_id and currency columns
			f.Set(reflect.ValueOf(&event.Ecommerce{OrderID: "o", Revenue: 1.5, Subtotal: 2, Tax: 3, Shipping: 4, Discount: 5.25, Currency: "EUR",
				OriginalCurrency: "USD", OriginalRevenue: 1.75, FXRate: 0.8}))
			for col, v := range map[string]any{"revenue": "1.5000", "revenue_subtotal": "2.0000", "revenue_tax": "3.0000",
				"revenue_shipping": "4.0000", "revenue_discount": "5.2500", "order_id": "o", "currency": "EUR",
				"original_currency": "USD", "original_revenue": "1.7500", "fx_rate": 0.8} {
				want[col] = v
			}
			continue
		default:
			t.Fatalf("unhandled kind %s for field %s", f.Kind(), v.Type().Field(i).Name)
		}
		col := snake(v.Type().Field(i).Name)
		if r, ok := rename[col]; ok {
			col = r
		}
		if col == "stack" { // written to app_exception_stacks (writeStacks), not to the events row
			continue
		}
		want[col] = f.Interface()
	}

	got := row(&e)
	if len(got) != len(columns) || len(columns) != len(want) {
		t.Fatalf("len(row)=%d len(columns)=%d fields=%d", len(got), len(columns), len(want))
	}
	for i, col := range columns {
		w, ok := want[col]
		if !ok {
			t.Errorf("column %q has no event.Event field", col)
			continue
		}
		if !reflect.DeepEqual(got[i], w) {
			t.Errorf("column %q: got %v, want %v", col, got[i], w)
		}
	}
}

func TestSnake(t *testing.T) {
	for in, want := range map[string]string{
		"OrgID": "org_id", "URL": "url", "UTMSource": "utm_source", "OSVersion": "os_version",
		"AIAgent": "ai_agent", "DurationMS": "duration_ms", "ReferrerHost": "referrer_host",
	} {
		if got := snake(in); got != want {
			t.Errorf("snake(%q)=%q, want %q", in, got, want)
		}
	}
}

func TestOpenInvalidDSN(t *testing.T) {
	for _, dsn := range []string{
		"clickhouse://u:secret@localhost:9000/db?dial_timeout=notaduration",
		"://u:secret@bad",
	} {
		_, err := Open(context.Background(), dsn)
		if err == nil {
			t.Fatalf("Open(%q): want error", dsn)
		}
		if strings.Contains(err.Error(), "secret") {
			t.Errorf("error leaks password: %v", err)
		}
	}
}

func TestWriteEventsEmpty(t *testing.T) {
	if err := (&DB{}).WriteEvents(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
}

func TestDedupToken(t *testing.T) {
	a, b, c := event.Event{EventID: [16]byte{1}}, event.Event{EventID: [16]byte{2}}, event.Event{EventID: [16]byte{3}}
	if dedupToken([]event.Event{a, b}) != dedupToken([]event.Event{b, a}) {
		t.Error("token depends on order")
	}
	if dedupToken([]event.Event{a, b}) == dedupToken([]event.Event{a, c}) {
		t.Error("different sets share a token")
	}
}
