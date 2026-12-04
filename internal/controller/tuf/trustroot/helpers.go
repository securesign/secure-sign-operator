package trustroot

import (
	"fmt"
	"slices"

	rhtasv1 "github.com/securesign/operator/api/v1"
)

// ErrorResolveServiceUrl is returned when a legacy init/migration path cannot
// resolve a component service URL.
var ErrorResolveServiceUrl = fmt.Errorf("failed to resolve service url")

// LegacyBinding finds the binding for a legacy target. Older objects can store
// it as a single unnamed binding. An empty binding allows service autodiscovery.
func LegacyBinding[T TrustRootBinder](bindings []T, key string) TrustRootBinder {
	index := slices.IndexFunc(bindings, func(t T) bool {
		return t.GetName() == key
	})
	if index >= 0 {
		return bindings[index]
	}
	if len(bindings) == 1 && bindings[0].GetName() == "" {
		return bindings[0]
	}
	return rhtasv1.TrustRootBinding{}
}
