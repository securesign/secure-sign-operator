# Installing on OpenShift

## Install from OperatorHub (recommended)

1. In the OpenShift web console, navigate to **Operators > OperatorHub**
2. Search for **Red Hat Trusted Artifact Signer**
3. Click **Install** and accept the default settings:
   - **Update channel**: `stable`
   - **Installation mode**: All namespaces
   - **Installed Namespace**: `openshift-rhtas-operator`
4. Click **Install** and wait for the operator to reach **Succeeded** status

Alternatively, create the Subscription directly:

```yaml
apiVersion: operators.coreos.com/v1alpha1
kind: Subscription
metadata:
  name: rhtas-operator
  namespace: openshift-rhtas-operator
spec:
  channel: stable
  name: rhtas-operator
  source: redhat-operators
  sourceNamespace: openshift-marketplace
  installPlanApproval: Automatic
```

```sh
oc create namespace openshift-rhtas-operator
oc apply -f subscription.yaml
```

## Install via kustomize

For environments without OLM or for pinning to a specific version:

```sh
oc apply --kustomize https://github.com/securesign/secure-sign-operator/config/overlays/openshift?ref=<tag-or-branch>
```

Or clone the repository and apply locally:

```sh
git clone --branch <tag> https://github.com/securesign/secure-sign-operator.git
cd secure-sign-operator
oc apply --kustomize config/overlays/openshift
```

## Verify

```sh
oc get pods -n openshift-rhtas-operator
```

The operator pod should be `1/1 Running`. Prometheus scraping is configured automatically via a ServiceMonitor with service-serving-cert TLS.

## Monitor TUF expiration

The operator creates a `tuf-expiry-exporter` Deployment and a `tuf-expiry-metrics` Service, ServiceMonitor, and PrometheusRule in the same namespace as TUF. Enable [OpenShift user workload monitoring](https://docs.redhat.com/en/documentation/monitoring_stack_for_red_hat_openshift/4.20/html/configuring_user_workload_monitoring/preparing-to-configure-the-monitoring-stack-uwm) for that namespace. Configure an [Alertmanager receiver](https://docs.redhat.com/en/documentation/monitoring_stack_for_red_hat_openshift/4.20/html/configuring_user_workload_monitoring/configuring-alerts-and-notifications-uwm) to receive notifications outside the OpenShift console.

| Alert | When it fires | What to check |
|---|---|---|
| `RHTASTUFExpiring` | A published metadata role or an active Fulcio or TSA certificate expires within the warning window, 30 days by default. It resolves when `RHTASTUFExpired` starts firing, five minutes after the deadline. | Schedule a metadata refresh or certificate rotation for the reported instance. |
| `RHTASTUFExpired` | A published metadata role or an active Fulcio or TSA certificate has expired. | Refresh the metadata or rotate the affected certificate chain. |
| `RHTASTUFExpirationMonitoringUnavailable` | OpenShift cannot scrape expiration metrics, or the exporter cannot read the published repository. | Check the scrape target and the `tuf-expiry-exporter` Deployment and logs. |

If the exporter cannot read consistent metadata, it publishes no expiration
dates for that instance, so the expiry alerts for that instance resolve. Treat
`RHTASTUFExpirationMonitoringUnavailable` as a reason to check expiration
manually. The exporter logs its instance, repository URL, and listen address
at startup and logs read errors. It reads through the internal TUF Service.
TUF serving continues independently of the exporter.

Certificate alerts name the subject common name and the SHA-256 fingerprint,
because one chain contributes a separate alert for each of its certificates.

Use the refresh or certificate rotation procedures in the
[RHTAS administration guide](https://docs.redhat.com/en/documentation/red_hat_trusted_artifact_signer/1.5/administer-rotate_your_certificates_and_keys).
The exporter reads the published repository on each scrape. Alerts reflect
the new dates after the updated metadata or certificate chain is published.

### Configure expiration monitoring

Expiration monitoring is on by default. Change it on the Tuf spec, either
standalone or under `spec.tuf` of a Securesign resource:

```yaml
spec:
  monitoring:
    # Shorten the warning for roles that are refreshed more often than monthly.
    expirationWarning: 168h
    metrics:
      # false also removes the exporter Deployment and the metrics Service,
      # and turns off alerting whatever serviceMonitor says.
      enabled: true
    serviceMonitor:
      # false keeps the metrics but removes the ServiceMonitor and the PrometheusRule.
      enabled: true
```

Turning a switch off removes the affected resources that the Tuf owns. Resources with reconciliation paused remain in place.

If a resource with one of these names already exists and the Tuf does not control it, the operator preserves it and emits a `TufExpiryMonitoringFailed` warning on the Tuf resource. TUF keeps serving.

The operator owns the generated resources and restores its own fields, so
edits to the `tuf-expiry-metrics` PrometheusRule are overwritten on the next
reconcile. To hand-tune the rules, pause reconciliation of that PrometheusRule.

```sh
oc annotate prometheusrule tuf-expiry-metrics -n trusted-artifact-signer \
  rhtas.redhat.com/pause-reconciliation=true
```

The operator then leaves that object alone until the annotation is removed,
including when monitoring is switched off.

With alerting enabled, deleting a generated ServiceMonitor or PrometheusRule
triggers reconciliation if the operator found both monitoring APIs at startup.
If either API was unavailable at startup, the operator checks for missing
resources on a ten-minute interval until it restarts.

When alerting is enabled and either monitoring API is missing, a `TufExpiryMonitoringAPIMissing` warning on the Tuf resource names the missing API.

## Uninstall

**OLM install**: Delete the Subscription and ClusterServiceVersion from the OpenShift web console, or:

```sh
oc delete subscription rhtas-operator -n openshift-rhtas-operator
oc delete csv -n openshift-rhtas-operator -l operators.coreos.com/rhtas-operator.openshift-rhtas-operator
```

**Kustomize install**:

```sh
oc delete --kustomize config/overlays/openshift
```
