package v1

import (
	"context"
	"encoding/json"
	"fmt"

	admissionv1 "k8s.io/api/admission/v1"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"
)

func previousAdmissionObject[T any](ctx context.Context) (*T, error) {
	req, err := admission.RequestFromContext(ctx)
	if err != nil || req.Operation != admissionv1.Update {
		return nil, nil
	}
	previous := new(T)
	if err := json.Unmarshal(req.OldObject.Raw, previous); err != nil {
		return nil, fmt.Errorf("decode previous object: %w", err)
	}
	return previous, nil
}

func setDefault[T comparable](dst *T, val T) {
	if dst == nil {
		return
	}
	var zero T
	if *dst == zero {
		*dst = val
	}
}

func setDefaultSlice[T any](dst *[]T, val []T) {
	if dst == nil {
		return
	}
	if len(*dst) == 0 {
		*dst = val
	}
}
