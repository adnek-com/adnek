package semantic

import (
	"errors"
	"reflect"
	"testing"
)

func TestParseSegment(t *testing.T) {
	c := DefaultCatalog()
	for _, tc := range []struct {
		in   string
		want []Filter
	}{
		{"", nil},
		{"country==DE", []Filter{{Dimension: "country", Op: "eq", Values: []string{"DE"}}}},
		{"country==DE,country==AT;device_type==mobile", []Filter{
			{Dimension: "country", Op: "in", Values: []string{"DE", "AT"}},
			{Dimension: "device_type", Op: "eq", Values: []string{"mobile"}},
		}},
		{"country!=DE;country!=AT", []Filter{{Dimension: "country", Op: "not_in", Values: []string{"DE", "AT"}}}},
		{"page=@%2Fdocs%3Ba%2Cb", []Filter{{Dimension: "page", Op: "contains", Values: []string{"/docs;a,b"}}}}, // encoded ; and , stay values
		{"page=^%2Fblog", []Filter{{Dimension: "page", Op: "starts_with", Values: []string{"/blog"}}}},
		{"props.plan==pro", []Filter{{Dimension: "props.plan", Op: "eq", Values: []string{"pro"}}}},
	} {
		got, err := c.ParseSegment(tc.in)
		if err != nil || !reflect.DeepEqual(got, tc.want) {
			t.Errorf("ParseSegment(%q) = %+v, %v; want %+v", tc.in, got, err, tc.want)
		}
	}
	for _, bad := range []string{
		"country", "country==DE,device_type==mobile", "country!=DE,country!=AT", "page=~^/a", "nope==1",
		"page=@a,page=@b", "country==%E0%A4%A", "props.bad key==x",
	} {
		if _, err := c.ParseSegment(bad); !errors.Is(err, ErrInvalidQuery) {
			t.Errorf("ParseSegment(%q) err = %v, want ErrInvalidQuery", bad, err)
		}
	}
}
