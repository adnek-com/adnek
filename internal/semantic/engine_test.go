package semantic

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"reflect"
	"testing"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
)

type fakeConn struct {
	driver.Conn
	rows     *fakeRows
	gotSQL   string
	gotArgs  []any
	deadline bool
}

func (f *fakeConn) Query(ctx context.Context, sql string, args ...any) (driver.Rows, error) {
	f.gotSQL, f.gotArgs = sql, args
	_, f.deadline = ctx.Deadline()
	return f.rows, nil
}

type fakeCol struct {
	driver.ColumnType
	t reflect.Type
}

func (c fakeCol) ScanType() reflect.Type { return c.t }

type fakeRows struct {
	driver.Rows
	types  []driver.ColumnType
	data   [][]any
	totals []any // nil: no totals block
	i      int
}

func (r *fakeRows) ColumnTypes() []driver.ColumnType { return r.types }
func (r *fakeRows) Next() bool                       { r.i++; return r.i <= len(r.data) }
func (r *fakeRows) Close() error                     { return nil }
func (r *fakeRows) Err() error                       { return nil }
func (r *fakeRows) Scan(dest ...any) error           { return set(dest, r.data[r.i-1]) }
func (r *fakeRows) Totals(dest ...any) error {
	if r.i <= len(r.data) {
		return errors.New("Totals before the last Next")
	}
	if r.totals == nil {
		return sql.ErrNoRows
	}
	return set(dest, r.totals)
}

func set(dest, row []any) error {
	for i, v := range row {
		reflect.ValueOf(dest[i]).Elem().Set(reflect.ValueOf(v))
	}
	return nil
}

func TestEngineRun(t *testing.T) {
	conn := &fakeConn{rows: &fakeRows{
		types: []driver.ColumnType{
			fakeCol{t: reflect.TypeFor[time.Time]()},
			fakeCol{t: reflect.TypeFor[string]()},
			fakeCol{t: reflect.TypeFor[uint64]()},
		},
		data: [][]any{
			{time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC), "DE", uint64(42)},
			{time.Date(2026, 7, 2, 0, 0, 0, 0, time.UTC), "\x00\x00", uint64(1)},
		},
	}}
	e := NewEngine(conn, DefaultCatalog(), 1500*time.Millisecond)
	res, err := e.Run(context.Background(), Scope{OrgID: 9, SiteIDs: []uint32{1}}, Query{SiteIDs: []uint32{1}, From: "2026-07-01", To: "2026-07-02",
		Timezone: "Europe/Berlin", Metrics: []string{"visitors"}, Dimensions: []string{"region"}, Interval: "day"})
	if err != nil {
		t.Fatal(err)
	}
	if !conn.deadline {
		t.Error("query context has no deadline")
	}
	if conn.gotArgs[0] != uint32(9) {
		t.Errorf("first arg = %v, want org id 9", conn.gotArgs[0])
	}
	want := [][]any{{"2026-07-01", "DE", uint64(42)}, {"2026-07-02", "", uint64(1)}}
	if !reflect.DeepEqual(res.Rows, want) {
		t.Errorf("rows = %#v, want %#v", res.Rows, want)
	}
	if len(res.Columns) != 3 || res.Columns[0].ID != "date" {
		t.Errorf("columns = %v", res.Columns)
	}
}

func TestEngineRunTotals(t *testing.T) {
	str, num := fakeCol{t: reflect.TypeFor[string]()}, fakeCol{t: reflect.TypeFor[uint64]()}
	flt := fakeCol{t: reflect.TypeFor[float64]()}
	tests := []struct {
		name string
		q    Query
		rows *fakeRows
		want map[string]any
	}{
		{
			name: "grouped reads the WITH TOTALS row, metrics only",
			q:    Query{Dimensions: []string{"country"}, Metrics: []string{"visitors", "bounce_rate"}, Totals: true},
			rows: &fakeRows{types: []driver.ColumnType{str, num, flt}, data: [][]any{{"DE", uint64(3), 50.0}, {"AT", uint64(2), 0.0}},
				totals: []any{"", uint64(4), 40.0}},
			want: map[string]any{"visitors": uint64(4), "bounce_rate": 40.0},
		},
		{
			name: "ungrouped copies the single row",
			q:    Query{Metrics: []string{"visitors"}, Totals: true},
			rows: &fakeRows{types: []driver.ColumnType{num}, data: [][]any{{uint64(9)}}},
			want: map[string]any{"visitors": uint64(9)},
		},
		{
			name: "NaN total becomes null",
			q:    Query{Metrics: []string{"bounce_rate"}, Totals: true},
			rows: &fakeRows{types: []driver.ColumnType{flt}, data: [][]any{{math.NaN()}}},
			want: map[string]any{"bounce_rate": nil},
		},
		{
			name: "no totals block",
			q:    Query{Dimensions: []string{"country"}, Metrics: []string{"visitors"}, Totals: true},
			rows: &fakeRows{types: []driver.ColumnType{str, num}},
		},
		{
			name: "not requested",
			q:    Query{Dimensions: []string{"country"}, Metrics: []string{"visitors"}},
			rows: &fakeRows{types: []driver.ColumnType{str, num}, totals: []any{"", uint64(1)}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.q.SiteIDs, tt.q.From, tt.q.To = []uint32{1}, "2026-01-01", "2026-01-01"
			// One fake result per query: the raw catalog never looks up the rollup first.
			res, err := NewEngine(&fakeConn{rows: tt.rows}, DefaultCatalog().RawOnly(), time.Second).Run(context.Background(), Scope{OrgID: 1, SiteIDs: []uint32{1}}, tt.q)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(res.Totals, tt.want) {
				t.Errorf("totals = %#v, want %#v", res.Totals, tt.want)
			}
		})
	}
}

func TestEngineRunInvalid(t *testing.T) {
	_, err := NewEngine(&fakeConn{}, DefaultCatalog(), time.Second).Run(context.Background(), Scope{OrgID: 1}, Query{})
	if !errors.Is(err, ErrInvalidQuery) {
		t.Fatalf("err = %v, want ErrInvalidQuery", err)
	}
}

func TestNormalize(t *testing.T) {
	berlin, _ := time.LoadLocation("Europe/Berlin")
	hour := time.Date(2026, 7, 1, 8, 0, 0, 0, time.UTC)
	tests := []struct {
		in       any
		interval string
		want     any
	}{
		{hour, "hour", "2026-07-01T10:00:00+02:00"},
		{time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC), "month", "2026-07-01"},
		{"AT\x00", "", "AT"},
		{math.NaN(), "", nil},
		{math.Inf(1), "", nil},
		{1.5, "", 1.5},
		{uint64(3), "", uint64(3)},
	}
	for _, tt := range tests {
		if got := normalize(tt.in, tt.interval, berlin); !reflect.DeepEqual(got, tt.want) {
			t.Errorf("normalize(%v, %q) = %#v, want %#v", tt.in, tt.interval, got, tt.want)
		}
	}
}
