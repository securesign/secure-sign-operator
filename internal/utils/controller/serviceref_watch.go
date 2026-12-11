package controller

import (
	"context"

	rhtasv1 "github.com/securesign/operator/api/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

func ServiceRefWatch(cl client.Client, listObj client.ObjectList, getRef func(client.Object) rhtasv1.ServiceReference) handler.MapFunc {
	return func(ctx context.Context, object client.Object) []reconcile.Request {
		list := listObj.DeepCopyObject().(client.ObjectList)
		if err := cl.List(ctx, list); err != nil {
			return nil
		}
		items, err := meta.ExtractList(list)
		if err != nil {
			return nil
		}
		var requests []reconcile.Request
		for _, raw := range items {
			item, ok := raw.(client.Object)
			if !ok {
				continue
			}
			sr := getRef(item)
			switch {
			// serviceRef binding
			case sr.Ref != nil:
				if sr.Ref.Name == object.GetName() && sr.Ref.Namespace == object.GetNamespace() {
					requests = append(requests, reconcile.Request{NamespacedName: types.NamespacedName{Namespace: item.GetNamespace(), Name: item.GetName()}})
				}
			// autodiscovery
			case sr.URL == "":
				if item.GetNamespace() == object.GetNamespace() {
					requests = append(requests, reconcile.Request{NamespacedName: types.NamespacedName{Namespace: item.GetNamespace(), Name: item.GetName()}})
				}
			}
		}
		return requests
	}
}

func ServiceReferenceGrantWatch(cl client.Client, listObj client.ObjectList) handler.MapFunc {
	return func(ctx context.Context, object client.Object) []reconcile.Request {
		grant, ok := object.(*rhtasv1.ServiceReferenceGrant)
		if !ok {
			return nil
		}
		requests := make([]reconcile.Request, 0)
		seen := make(map[types.NamespacedName]struct{})
		for _, namespace := range grant.Spec.FromNamespaces {
			list := listObj.DeepCopyObject().(client.ObjectList)
			if err := cl.List(ctx, list, client.InNamespace(namespace)); err != nil {
				log.FromContext(ctx).Error(err, "could not list referencing resources for ServiceReferenceGrant", "namespace", namespace)
				continue
			}
			items, err := meta.ExtractList(list)
			if err != nil {
				log.FromContext(ctx).Error(err, "could not extract referencing resources for ServiceReferenceGrant", "namespace", namespace)
				continue
			}
			for _, raw := range items {
				item, ok := raw.(client.Object)
				if !ok {
					continue
				}
				key := types.NamespacedName{Namespace: item.GetNamespace(), Name: item.GetName()}
				if _, exists := seen[key]; exists {
					continue
				}
				seen[key] = struct{}{}
				requests = append(requests, reconcile.Request{NamespacedName: key})
			}
		}
		return requests
	}
}
