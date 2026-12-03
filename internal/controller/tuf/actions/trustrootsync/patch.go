package trustrootsync

import (
	"encoding/json"
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"strings"

	patchapply "github.com/evanphx/json-patch/v5"
	"github.com/go-openapi/jsonpointer"
	"github.com/securesign/operator/internal/controller/tuf/trustroot"
	"gomodules.xyz/jsonpatch/v2"
)

var indexedArrayPath = regexp.MustCompile(`^(/components/[^/]+/[^/]+(/[^/]+)+)/([0-9]+|-)$`)

// JSONPatchOption modifies generated operations before validation.
type JSONPatchOption func(actual, desired trustroot.ResolvedTrustRootDocument, patch *[]jsonpatch.Operation) error

func createJSONPatch(actual, desired trustroot.ResolvedTrustRootDocument, options ...JSONPatchOption) ([]jsonpatch.Operation, error) {
	actualJSON, err := json.Marshal(actual)
	if err != nil {
		return nil, err
	}

	desiredJSON, err := json.Marshal(desired)
	if err != nil {
		return nil, err
	}

	patch, err := jsonpatch.CreatePatch(actualJSON, desiredJSON)
	if err != nil {
		return nil, err
	}

	for _, option := range options {
		if err := option(actual, desired, &patch); err != nil {
			return nil, err
		}
	}
	return patch, nil
}

func setAPIVersion(apiVersion string) JSONPatchOption {
	return func(_, _ trustroot.ResolvedTrustRootDocument, patch *[]jsonpatch.Operation) error {
		*patch = slices.Insert(*patch, 0, jsonpatch.NewOperation("test", "/apiVersion", apiVersion))
		return nil
	}
}

func atomicArrays() JSONPatchOption {
	return func(_, desired trustroot.ResolvedTrustRootDocument, patch *[]jsonpatch.Operation) error {
		result := make([]jsonpatch.Operation, 0, len(*patch))
		replaced := make(map[string]struct{})

		for _, op := range *patch {
			match := indexedArrayPath.FindStringSubmatch(op.Path)
			if match == nil || op.Operation == "test" {
				result = append(result, op)
				continue
			}

			arrayPath := match[1]
			if _, ok := replaced[arrayPath]; ok {
				continue
			}

			pointer, err := jsonpointer.New(arrayPath)
			if err != nil {
				return err
			}
			value, kind, err := pointer.Get(desired)
			if err != nil {
				return fmt.Errorf("resolve patch path %q: %w", arrayPath, err)
			}
			if kind != reflect.Slice && kind != reflect.Array {
				result = append(result, op)
				continue
			}

			result = append(result, jsonpatch.NewOperation("replace", arrayPath, value))
			replaced[arrayPath] = struct{}{}
		}

		*patch = result
		return nil
	}
}

func noEmptyAddOps() JSONPatchOption {
	return func(_, desired trustroot.ResolvedTrustRootDocument, patch *[]jsonpatch.Operation) error {
		result := make([]jsonpatch.Operation, 0, len(*patch))
		for _, op := range *patch {
			if op.Operation == "add" {
				if op.Value == nil {
					continue
				}
				pointer, err := jsonpointer.New(op.Path)
				if err != nil {
					return err
				}
				value, _, err := pointer.Get(desired)
				if err != nil {
					return fmt.Errorf("resolve patch path %q: %w", op.Path, err)
				}
				// A name-only target resolves to a zero binding, encoded as a JSON object.
				if reflect.DeepEqual(value, trustroot.ResolvedBinding{}) {
					continue
				}
			}
			result = append(result, op)
		}
		*patch = result
		return nil
	}
}

func validatePatch(patch []jsonpatch.Operation) error {
	if len(patch) < 2 {
		return fmt.Errorf("patch must have at least 2 operations, first one is apiVersion test and all others are the actual patch part")
	} else if patch[0].Operation != "test" || patch[0].Path != "/apiVersion" {
		return fmt.Errorf("first operation must be apiVersion test")
	}
	for _, op := range patch {
		parts := strings.Split(op.Path, "/")

		switch op.Operation {
		case "replace":
			switch {
			case len(parts) < 5:
				return fmt.Errorf("replace operations are supported only on the component level (eg. /components/rekor/rekor.pub/*)")
			case parts[4] == "material":
				return fmt.Errorf("replace operation is not allowed on material path: %s", op.Path)
			}
		case "add":
			if len(parts) != 4 {
				return fmt.Errorf("add operations are supported only on the component level (eg. /components/rekor/rekor.pub)")
			}
			if op.Value == nil {
				return fmt.Errorf("add operation with empty value is not allowed: %s", op.Path)
			}
		}
	}
	return nil
}

func applyPatch(status trustroot.ResolvedTrustRootDocument, patchString string) (*trustroot.ResolvedTrustRootDocument, error) {
	patch, err := patchapply.DecodePatch([]byte(patchString))
	if err != nil {
		return nil, err
	}

	resolved, err := json.Marshal(status)
	if err != nil {
		return nil, err
	}
	resolved, err = patch.Apply(resolved)
	if err != nil {
		return nil, err
	}
	resolvedTrustRootDocument := trustroot.ResolvedTrustRootDocument{}
	if err := json.Unmarshal(resolved, &resolvedTrustRootDocument); err != nil {
		return nil, err
	}
	return &resolvedTrustRootDocument, nil
}
