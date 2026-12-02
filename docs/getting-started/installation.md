# Installation

The webhook runs as a sidecar in the external-dns pod. The official external-dns Helm chart supports this directly.

## 1. Prepare the router

Create the ACL and the login as described in [Router Setup](../configuration/openwrt.md).

## 2. Create the secret

```bash
kubectl create namespace external-dns-openwrt
kubectl create secret generic openwrt-credentials \
  --namespace external-dns-openwrt \
  --from-literal=password=YOUR_PASSWORD
```

## 3. Write the values

```yaml title="values.yaml"
provider:
  name: webhook
  webhook:
    image:
      repository: ghcr.io/lexfrei/external-dns-openwrt-webhook
      tag: latest # pin a release tag in production
    env:
      - name: WEBHOOK_OPENWRT_HOST
        value: "https://192.0.2.1"
      - name: WEBHOOK_OPENWRT_USERNAME
        value: external-dns
      - name: WEBHOOK_OPENWRT_PASSWORD
        valueFrom:
          secretKeyRef:
            name: openwrt-credentials
            key: password
    livenessProbe:
      httpGet:
        path: /healthz
        port: 8080
      initialDelaySeconds: 10
      periodSeconds: 10
    readinessProbe:
      httpGet:
        path: /readyz
        port: 8080
      initialDelaySeconds: 10
      periodSeconds: 10
      timeoutSeconds: 10

registry: noop
policy: sync
terminationGracePeriodSeconds: 160
extraArgs:
  webhook-provider-read-timeout: 60s
  webhook-provider-write-timeout: 60s
sources:
  - service
  - ingress
domainFilters:
  - example.com
```

`registry: noop` is required. The webhook records ownership on the router itself, and the router cannot store the TXT records the default registry relies on. Do not set `txtOwnerId` or `txtPrefix`.

The readiness probe's `timeoutSeconds` stays above the 8 seconds a readiness check may take when its cached result has expired; the chart's default of 5 seconds would fail the probe while the check is still running. `/healthz` answers at once, so the liveness probe keeps the chart default.

`terminationGracePeriodSeconds` lets the webhook finish a request in flight when the kubelet stops its container. The webhook waits up to `WEBHOOK_SERVER_WRITE_TIMEOUT` (150s by default) for that request before it exits, and the kubelet kills the container `terminationGracePeriodSeconds` after the stop signal, 30 seconds unless set, so keep it above the write timeout. See [external-dns restarts over and over](../guides/troubleshooting.md#external-dns-restarts-over-and-over).

A stock router serves HTTPS with a self-signed certificate. Either add `WEBHOOK_OPENWRT_SKIP_TLS_VERIFY: "true"` or make the certificate verifiable, see [TLS](../configuration/openwrt.md#tls).

## 4. Deploy

```bash
helm repo add external-dns https://kubernetes-sigs.github.io/external-dns/
helm repo update
helm upgrade --install external-dns-openwrt external-dns/external-dns \
  --version 1.24.0 \
  --namespace external-dns-openwrt \
  --values values.yaml
```

## 5. Verify

```bash
kubectl get pods --namespace external-dns-openwrt
kubectl logs --namespace external-dns-openwrt deployment/external-dns-openwrt --container webhook
```

The pod becomes ready only after the webhook has read the records from the router, so a ready pod means the login and the ACL work.

The `external-dns` container may restart once when the pod first starts. See [external-dns restarts once at start](../guides/troubleshooting.md#external-dns-restarts-once-at-start).

## Images

Release images are published to `ghcr.io/lexfrei/external-dns-openwrt-webhook` for `linux/amd64` and `linux/arm64` and are signed with cosign. Tags have no `v` prefix: git tag `v1.2.3` gives image tag `1.2.3`.
