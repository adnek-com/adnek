package collector

import (
	"maps"
	"strconv"

	"github.com/adnek-com/adnek/internal/session"
	"github.com/adnek-com/adnek/internal/sites"
)

// withAlias marks a consented event with the visitor's cookieless id of the same request (session.AliasProp, hex), so
// the worker can continue a visit that started cookieless before the visitor consented (session.Store.Adopt) instead
// of splitting it and losing its campaign (docs/privacy-and-compliance.md). The prop never reaches storage: the
// worker removes it. Other events, and every event in consent mode required (no cookieless visits), keep their props.
// ponytail: the alias travels as a reserved prop because event.Raw has no field for it; make it a Raw field when the
// wire format changes anyway.
func withAlias(props map[string]string, vid, cookieless uint64, priv sites.Privacy) map[string]string {
	if vid == cookieless || priv.ConsentMode == sites.ConsentRequired {
		return props
	}
	props = maps.Clone(props)
	if props == nil {
		props = map[string]string{}
	}
	props[session.AliasProp] = strconv.FormatUint(cookieless, 16)
	return props
}
