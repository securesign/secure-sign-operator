package actions

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	rhtasv1 "github.com/securesign/operator/api/v1"
	"github.com/securesign/operator/internal/action"
	"github.com/securesign/operator/internal/controller/traits"
	"github.com/securesign/operator/internal/controller/tuf/constants"
	fipsutil "github.com/securesign/operator/internal/utils/fips"
	"github.com/securesign/operator/internal/utils/kubernetes"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	corev1ac "k8s.io/client-go/applyconfigurations/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func NewRefreshCronJobsAction(reader client.Reader) action.Action[*rhtasv1.Tuf] {
	return &refreshCronJobs{reader: reader}
}

func NewRefreshCronJobsCleanupAction(reader client.Reader) *refreshCronJobs {
	return &refreshCronJobs{reader: reader, cleanupOnly: true}
}

type refreshCronJobs struct {
	action.BaseAction
	reader      client.Reader
	cleanupOnly bool
}

func (a *refreshCronJobs) Name() string {
	if a.cleanupOnly {
		return "clean up metadata refresh CronJobs"
	}
	return "reconcile metadata refresh CronJobs"
}

func (a *refreshCronJobs) CanHandle(_ context.Context, tuf *rhtasv1.Tuf) bool {
	if a.cleanupOnly {
		return true
	}
	if !CanRefreshMetadata(tuf) {
		return false
	}
	if !fipsutil.Enabled() {
		return true
	}
	// The FIPS action can be skipped while Ready is in Failure.
	condition := meta.FindStatusCondition(tuf.Status.Conditions, fipsutil.FIPSCondition)
	return condition != nil && condition.Status == metav1.ConditionTrue && condition.ObservedGeneration == tuf.Generation
}

// CanRefreshMetadata checks whether the repository is eligible for refresh.
func CanRefreshMetadata(tuf *rhtasv1.Tuf) bool {
	return tuf.Spec.Metadata != nil && tuf.Spec.Metadata.RoleAutoRefresh && tuf.Status.PvcName != "" &&
		meta.IsStatusConditionTrue(tuf.Status.Conditions, constants.RepositoryCondition) &&
		tuf.Annotations[constants.RepositoryVersionAnnotation] == constants.TufVersionV1
}

type refreshRole string

const (
	refreshRoot      refreshRole = "root"
	refreshTargets   refreshRole = "targets"
	refreshSnapshot  refreshRole = "snapshot"
	refreshTimestamp refreshRole = "timestamp"
)

// The slice for each role contains exactly the signers that tufcli needs.
var refreshRoles = []struct {
	role  refreshRole
	chain []refreshRole
}{
	{refreshRoot, []refreshRole{refreshRoot}},
	{refreshTargets, []refreshRole{refreshTargets, refreshSnapshot, refreshTimestamp}},
	{refreshSnapshot, []refreshRole{refreshSnapshot, refreshTimestamp}},
	{refreshTimestamp, []refreshRole{refreshTimestamp}},
}

func (a *refreshCronJobs) Handle(ctx context.Context, tuf *rhtasv1.Tuf) *action.Result {
	if !CanRefreshMetadata(tuf) || (a.cleanupOnly && fipsutil.Enabled() &&
		meta.IsStatusConditionFalse(tuf.Status.Conditions, fipsutil.FIPSCondition)) {
		return a.DeleteAll(ctx, tuf)
	}
	metadata := tuf.Spec.Metadata
	roles := map[refreshRole]*rhtasv1.TufRoleConfig{
		refreshRoot: metadata.Root, refreshTargets: metadata.Targets,
		refreshSnapshot: metadata.Snapshot, refreshTimestamp: metadata.Timestamp,
	}
	return a.sync(ctx, tuf, roles, a.cleanupOnly)
}

// DeleteAll stops refresh when a rollout gate blocks the component.
func (a *refreshCronJobs) DeleteAll(ctx context.Context, tuf *rhtasv1.Tuf) *action.Result {
	return a.sync(ctx, tuf, nil, true)
}

func (a *refreshCronJobs) sync(ctx context.Context, tuf *rhtasv1.Tuf, roles map[refreshRole]*rhtasv1.TufRoleConfig, cleanupOnly bool) *action.Result {
	var waiting bool
	var syncErr error
	account := ""
	for _, spec := range refreshRoles {
		configured := refreshConfigured(roles, spec.chain)
		// Cleanup handles obsolete schedules. Apply handles configured schedules after the gates.
		if configured == cleanupOnly {
			continue
		}
		name := refreshResourceName(tuf.Name, string(spec.role))
		live := &batchv1.CronJob{}
		err := a.reader.Get(ctx, client.ObjectKey{Namespace: tuf.Namespace, Name: name}, live)
		exists := err == nil
		switch {
		case apierrors.IsNotFound(err):
			live.Namespace, live.Name = tuf.Namespace, name
		case err != nil:
			syncErr = errors.Join(syncErr, fmt.Errorf("could not read CronJob %s: %w", name, err))
			continue
		case !metav1.IsControlledBy(live, tuf):
			if configured {
				syncErr = errors.Join(syncErr, fmt.Errorf("CronJob %s already exists with a different owner", name))
			}
			continue
		}

		if !live.DeletionTimestamp.IsZero() {
			waiting = true
			continue
		}
		if !configured {
			if exists {
				// Wait for foreground deletion before the controller can start init or migration.
				err := a.Client.Delete(ctx, live, client.PropagationPolicy(metav1.DeletePropagationForeground),
					client.Preconditions{UID: &live.UID})
				if err != nil && !apierrors.IsNotFound(err) {
					syncErr = errors.Join(syncErr, fmt.Errorf("could not delete CronJob %s: %w", name, err))
				}
				waiting = waiting || err == nil
			}
			continue
		}
		if account == "" {
			account, err = a.ensureRefreshServiceAccount(ctx, tuf)
			if err != nil {
				return a.Error(ctx, err, tuf)
			}
		}
		job, err := buildRefreshCronJob(a.Client, tuf, name, account, spec.chain, roles)
		if err == nil {
			_, err = kubernetes.Apply(ctx, a.Client, job, live)
		}
		if err != nil {
			syncErr = errors.Join(syncErr, fmt.Errorf("could not reconcile CronJob %s: %w", name, err))
		}
	}
	if syncErr != nil {
		return a.Error(ctx, syncErr, tuf)
	}
	if waiting {
		return a.RequeueAfter(time.Second)
	}
	return a.Continue()
}

func refreshConfigured(roles map[refreshRole]*rhtasv1.TufRoleConfig, chain []refreshRole) bool {
	role := roles[chain[0]]
	if role == nil || role.ExpirationPolicy == nil || role.RefreshInterval == nil {
		return false
	}
	for _, name := range chain {
		if role := roles[name]; role == nil || role.Signer == nil {
			return false
		}
	}
	return true
}

func (a *refreshCronJobs) ensureRefreshServiceAccount(ctx context.Context, tuf *rhtasv1.Tuf) (string, error) {
	name := refreshResourceName(tuf.Name, "runner")
	live := &corev1.ServiceAccount{}
	key := client.ObjectKey{Namespace: tuf.Namespace, Name: name}
	err := a.reader.Get(ctx, key, live)
	if err != nil && !apierrors.IsNotFound(err) {
		return "", fmt.Errorf("could not read refresh ServiceAccount: %w", err)
	}
	if err == nil && !metav1.IsControlledBy(live, tuf) {
		return "", fmt.Errorf("refresh ServiceAccount %s already exists with a different owner", name)
	}
	live.Namespace, live.Name = tuf.Namespace, name
	sa, err := traits.Apply(
		corev1ac.ServiceAccount(name, tuf.Namespace).WithAutomountServiceAccountToken(false),
		traits.ControllerReference[*corev1ac.ServiceAccountApplyConfiguration](tuf, a.Client),
		traits.ImagePullSecrets(tuf.Spec.ImagePullSecrets...),
	)
	if err == nil {
		_, err = kubernetes.Apply(ctx, a.Client, sa, live)
	}
	if err != nil {
		return "", fmt.Errorf("could not reconcile refresh ServiceAccount: %w", err)
	}
	return name, nil
}

func refreshResourceName(name, role string) string {
	const cronJobNameLimit = 52
	suffix := "-tuf-refresh-" + role
	prefix := strings.ReplaceAll(name, ".", "-")
	if prefix == name && len(prefix)+len(suffix) <= cronJobNameLimit {
		return prefix + suffix
	}
	sum := sha256.Sum256([]byte(name))
	suffix = "-" + hex.EncodeToString(sum[:4]) + suffix
	return strings.TrimRight(prefix[:min(len(prefix), cronJobNameLimit-len(suffix))], "-") + suffix
}
