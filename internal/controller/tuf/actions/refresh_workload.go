package actions

import (
	"fmt"
	"path"
	"reflect"

	rhtasv1 "github.com/securesign/operator/api/v1"
	"github.com/securesign/operator/internal/controller/traits"
	"github.com/securesign/operator/internal/controller/tuf/constants"
	"github.com/securesign/operator/internal/images"
	"github.com/securesign/operator/internal/labels"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	batchv1ac "k8s.io/client-go/applyconfigurations/batch/v1"
	corev1ac "k8s.io/client-go/applyconfigurations/core/v1"
	metav1ac "k8s.io/client-go/applyconfigurations/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	refreshComponentName = "tuf-metadata-refresh"
	refreshRoleLabel     = labels.LabelNamespace + "/tuf-role"
	refreshRepository    = "/tuf-repository"
	refreshKeysVolume    = "signing-keys"
	refreshKeysPath      = "/signing-keys"
)

func buildRefreshCronJob(c client.Client, tuf *rhtasv1.Tuf, name, account string, chain []refreshRole, roles map[refreshRole]*rhtasv1.TufRoleConfig) (*batchv1ac.CronJobApplyConfiguration, error) {
	role := chain[0]
	policy := roles[role]
	var schedule string
	var deadline int64
	if role == refreshTimestamp {
		schedule, deadline = "0 * * * *", 30*60
	} else {
		schedule, deadline = "0 0 * * *", 6*60*60
	}
	args := []string{"refresh", "--role", string(role), "--root", path.Join(refreshRepository, "root.json"), "--outdir", refreshRepository,
		"--expiration-policy", policy.ExpirationPolicy.Duration.String(), "--refresh-interval", policy.RefreshInterval.Duration.String(),
		"--allow-expired-repo",
	}
	// Expired dependents get their own policy during recovery.
	for _, dependent := range chain[1:] {
		if expiry := roles[dependent].ExpirationPolicy; expiry != nil {
			args = append(args, "--"+string(dependent)+"-expiration-policy", expiry.Duration.String())
		}
	}

	jobLabels := labels.For(constants.ComponentName, refreshComponentName, tuf.Name)
	jobLabels[refreshRoleLabel] = string(role)
	container := corev1ac.Container().WithName(refreshComponentName).
		WithImage(images.Registry.Get(images.Tuf)).
		WithCommand("/usr/bin/tufcli").
		WithVolumeMounts(corev1ac.VolumeMount().WithName(constants.VolumeName).WithMountPath(refreshRepository))
	pod := corev1ac.PodSpec().WithRestartPolicy(corev1.RestartPolicyNever).
		WithAutomountServiceAccountToken(false).
		WithAffinity(corev1ac.Affinity().WithPodAffinity(corev1ac.PodAffinity().
			WithRequiredDuringSchedulingIgnoredDuringExecution(corev1ac.PodAffinityTerm().
				WithLabelSelector(metav1ac.LabelSelector().WithMatchLabels(labels.For(constants.ComponentName, constants.DeploymentName, tuf.Name))).
				WithTopologyKey("kubernetes.io/hostname")))).
		WithVolumes(corev1ac.Volume().WithName(constants.VolumeName).
			WithPersistentVolumeClaim(corev1ac.PersistentVolumeClaimVolumeSource().WithClaimName(tuf.Status.PvcName)))

	auth, args, err := configureRefreshSigners(pod, container, args, chain, roles)
	if err != nil {
		return nil, err
	}
	pod.WithContainers(container.WithArgs(args...))
	job := batchv1ac.JobSpec().WithBackoffLimit(0).WithActiveDeadlineSeconds(15 * 60).
		WithTemplate(corev1ac.PodTemplateSpec().WithLabels(jobLabels).WithSpec(pod))
	// Leave spec.suspend under administrator control.
	spec := batchv1ac.CronJobSpec().WithSchedule(schedule).WithTimeZone("Etc/UTC").
		WithConcurrencyPolicy(batchv1.ForbidConcurrent).WithStartingDeadlineSeconds(deadline).
		WithSuccessfulJobsHistoryLimit(1).WithFailedJobsHistoryLimit(2).
		WithJobTemplate(batchv1ac.JobTemplateSpec().WithLabels(jobLabels).WithSpec(job))

	return traits.Apply(batchv1ac.CronJob(name, tuf.Namespace).WithSpec(spec),
		traits.ControllerReference[*batchv1ac.CronJobApplyConfiguration](tuf, c),
		traits.Labels[*batchv1ac.CronJobApplyConfiguration](jobLabels),
		traits.WithCronJobPodSpecTraits(
			traits.SecurityContexts(refreshComponentName),
			traits.Proxy([]string{refreshComponentName}),
			traits.GODEBUG(tuf.Annotations, refreshComponentName),
			traits.TrustedCA(tuf.GetTrustedCA(), refreshComponentName),
			traits.Auth(auth, refreshComponentName),
			traits.ServiceAccount(account),
		),
	)
}

func configureRefreshSigners(pod *corev1ac.PodSpecApplyConfiguration, container *corev1ac.ContainerApplyConfiguration, args []string, chain []refreshRole, roles map[refreshRole]*rhtasv1.TufRoleConfig) (*rhtasv1.Auth, []string, error) {
	secretSources := make(map[string]*corev1ac.SecretProjectionApplyConfiguration)
	projected := corev1ac.ProjectedVolumeSource()
	var auth *rhtasv1.Auth
	for _, name := range chain {
		signer := roles[name].Signer
		switch {
		case signer.KeyRef != nil && signer.Kms == nil:
			key := signer.KeyRef
			fileName := string(name) + ".pem"
			source, ok := secretSources[key.Name]
			if !ok {
				source = corev1ac.SecretProjection().WithName(key.Name)
				secretSources[key.Name] = source
			}
			source.WithItems(corev1ac.KeyToPath().WithKey(key.Key).WithPath(fileName))
			args = append(args, "--key", path.Join(refreshKeysPath, fileName))
		case signer.Kms != nil && signer.KeyRef == nil:
			args = append(args, "--vault-key", signer.Kms.KeyResource)
			if signer.Auth != nil {
				if auth == nil {
					auth = &rhtasv1.Auth{}
				}
				if err := mergeRefreshAuth(auth, signer.Auth); err != nil {
					return nil, nil, fmt.Errorf("%s signer: %w", name, err)
				}
			}
		default:
			return nil, nil, fmt.Errorf("%s signer must set exactly one of keyRef or kms", name)
		}
	}
	if len(secretSources) > 0 {
		for _, name := range chain {
			key := roles[name].Signer.KeyRef
			if key == nil {
				continue
			}
			if source, exists := secretSources[key.Name]; exists {
				projected.WithSources(corev1ac.VolumeProjection().WithSecret(source))
				delete(secretSources, key.Name)
			}
		}
		pod.WithVolumes(corev1ac.Volume().WithName(refreshKeysVolume).WithProjected(projected))
		container.WithVolumeMounts(corev1ac.VolumeMount().WithName(refreshKeysVolume).WithMountPath(refreshKeysPath).WithReadOnly(true))
	}
	return auth, args, nil
}

func mergeRefreshAuth(merged, auth *rhtasv1.Auth) error {
	for _, env := range auth.Env {
		var found bool
		for _, existing := range merged.Env {
			if existing.Name == env.Name {
				if !reflect.DeepEqual(existing, env) {
					return fmt.Errorf("conflicting KMS authentication environment variable %s", env.Name)
				}
				found = true
				break
			}
		}
		if !found {
			merged.Env = append(merged.Env, env)
		}
	}
	for _, ref := range auth.SecretMount {
		var found bool
		for _, existing := range merged.SecretMount {
			if existing.Name == ref.Name {
				found = true
				break
			}
		}
		if !found {
			merged.SecretMount = append(merged.SecretMount, ref)
		}
	}
	return nil
}
