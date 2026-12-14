package api

import (
	"context"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/i18n"
)

type langKey struct{}

// requestLang is the language of human-readable response texts (error details, report previews, PDFs): the
// Accept-Language header (the web app sends its UI language), else the signed-in user's account language
// (users.locale), else English. Machine-readable fields (type, codes, location) never change.
func (h *handlers) requestLang(ctx context.Context) string {
	if l, _ := ctx.Value(langKey{}).(string); l != "" {
		return l
	}
	if p, ok := authz.FromContext(ctx); ok && p.Kind == authz.KindUser && h.o.IAM != nil {
		if u, err := h.o.IAM.User(ctx, p.UserID); err == nil {
			return i18n.Lang(u.Locale)
		}
	}
	return i18n.EN
}

// localizeErrors is the huma transformer that translates the title, detail and per-field messages of problem
// responses (internal/i18n catalog; unknown texts stay English). type and location stay as they are.
func (h *handlers) localizeErrors(ctx huma.Context, _ string, v any) (any, error) {
	var m *huma.ErrorModel
	switch e := v.(type) {
	case *huma.ErrorModel:
		m = e
	case *Problem:
		m = &e.ErrorModel
	default:
		return v, nil
	}
	lang := i18n.FromAcceptLanguage(ctx.Header("Accept-Language"))
	if lang == "" {
		lang = h.requestLang(ctx.Context())
	}
	localize(m, lang)
	withReasons(m)
	return v, nil
}

// withReasons appends the per-field reasons to the detail ("validation failed: body.name: expected …"): clients that
// show only the detail, the web UI among them, then say why a request was refused. errors[] stays as it is.
func withReasons(m *huma.ErrorModel) {
	var rs []string
	for _, d := range m.Errors {
		if d == nil || d.Message == "" {
			continue
		}
		if d.Location != "" {
			rs = append(rs, d.Location+": "+d.Message)
		} else {
			rs = append(rs, d.Message)
		}
	}
	if len(rs) > 0 {
		m.Detail = strings.TrimPrefix(m.Detail+": "+strings.Join(rs, "; "), ": ")
	}
}

// localize translates m in place (error values are built per request).
func localize(m *huma.ErrorModel, lang string) {
	if lang != i18n.DE {
		return
	}
	m.Title, m.Detail = i18n.Message(lang, m.Title), i18n.Message(lang, m.Detail)
	for _, d := range m.Errors {
		if d != nil {
			d.Message = i18n.Message(lang, d.Message)
		}
	}
}
