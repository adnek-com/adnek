package api

import (
	"net/http"
	"reflect"

	"github.com/danielgtaylor/huma/v2"

	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/event"
)

// ingestPath is served by the collector role (internal/collector, also as POST /api/event), not by this API; the
// operation is documented here so the wire format is part of the OpenAPI spec (schema from event.WireEvent).
const ingestPath = "/api/v1/ingest/events"

// registerIngest adds the tracking endpoint to the spec without mounting a handler.
func registerIngest(api huma.API) {
	oapi := api.OpenAPI()
	oapi.Components.SecuritySchemes["ingestToken"] = &huma.SecurityScheme{Type: "http", Scheme: "bearer",
		Description: "Service token (adks_…) with ingest:write, for backends. Never put it in a browser or app."}
	oapi.Components.SecuritySchemes["publishableKey"] = &huma.SecurityScheme{Type: "apiKey", In: "query", Name: "key",
		Description: "Publishable key (adkw_…) of one website or app, for browsers and apps; also accepted as the body field key per event."}
	ev := oapi.Components.Schemas.Schema(reflect.TypeFor[event.WireEvent](), true, "")
	body := &huma.Schema{OneOf: []*huma.Schema{ev, {Type: huma.TypeArray, Items: ev, MinItems: ptr(1), MaxItems: ptr(50)}}}
	problem := &huma.Schema{Type: huma.TypeObject, Properties: map[string]*huma.Schema{
		"title":  {Type: huma.TypeString},
		"detail": {Type: huma.TypeString},
		"invalid": {Type: huma.TypeArray, Description: "400 only: every invalid event of the request, by its position.",
			Items: &huma.Schema{Type: huma.TypeObject, Properties: map[string]*huma.Schema{
				"index": {Type: huma.TypeInteger}, "detail": {Type: huma.TypeString}}}},
	}}
	resp := func(desc string) *huma.Response {
		return &huma.Response{Description: desc, Content: map[string]*huma.MediaType{"application/problem+json": {Schema: problem}}}
	}
	oapi.AddOperation(&huma.Operation{
		OperationID: "ingestEvents", Method: http.MethodPost, Path: ingestPath, Tags: []string{"tracking"},
		Summary: "Send tracking events",
		Description: "One event or an array of 1 to 50 (docs/tracking/server-side.md). Credentials, in this order: " +
			"`Authorization: Bearer adks_…` (a service token with ingest:write on the event's site: no host check, visitor " +
			"overrides ip, ua, dnt and route, ts without sent correction, rate limit per token), a publishable key (`key` per " +
			"event or `?key=`; one site, optional allowed origins), or none (anonymous, the same as POST /api/event). The " +
			"collector answers 202 as soon as the events are queued, also for events it drops on purpose (bots, opt-out, Do Not " +
			"Track, exclusions, consent, no_key, key_origin, exception_rate: see the drop counts of the site). Served by the " +
			"collector role; the browser snippet never sends a token.",
		Extensions: map[string]any{"x-adnek-permission": string(authz.IngestWrite)},
		Security:   []map[string][]string{{"ingestToken": {}}, {"publishableKey": {}}, {}},
		RequestBody: &huma.RequestBody{Required: true, Content: map[string]*huma.MediaType{
			"application/json": {Schema: body}, "text/plain": {Schema: body}}},
		Responses: map[string]*huma.Response{
			"202": {Description: "Accepted (queued, or dropped on purpose)."},
			"400": resp("Invalid payload: malformed JSON, batch size, or invalid events (all listed in invalid; the batch is rejected " +
				"as a whole). Also an unknown or revoked key, a key of another site, a site the token does not cover, and ip, ua, " +
				"dnt or route without a token."),
			"401": resp("The Authorization header holds no active ingest token (unknown, revoked, expired, or without ingest:write on any site)."),
			"413": resp("Body over 64 KiB."),
			"429": resp("Rate limit exceeded; see Retry-After."),
			"503": resp("Queue unavailable; retry."),
		},
	})
}

func ptr[T any](v T) *T { return &v }
