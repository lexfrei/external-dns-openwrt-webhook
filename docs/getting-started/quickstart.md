# Quick Start

This creates one DNS record on the router from a Kubernetes Service.

## 1. Router

On the router, create the ACL and a login. Replace `YOUR_PASSWORD`.

```sh
cat > /usr/share/rpcd/acl.d/external-dns.json <<'ACL'
{
    "external-dns": {
        "description": "external-dns: manage DNS records in the dhcp config",
        "read": {
            "ubus": { "uci": [ "get" ] },
            "uci": [ "dhcp" ]
        },
        "write": {
            "ubus": { "uci": [ "add", "delete", "apply", "revert" ] },
            "uci": [ "dhcp" ]
        }
    }
}
ACL

uci add rpcd login
uci set rpcd.@login[-1].username='external-dns'
uci set rpcd.@login[-1].password="$(uhttpd -m 'YOUR_PASSWORD')"
uci add_list rpcd.@login[-1].read='external-dns'
uci add_list rpcd.@login[-1].write='external-dns'
uci commit rpcd
/etc/init.d/rpcd restart
```

## 2. Cluster

```bash
kubectl create namespace external-dns-openwrt
kubectl create secret generic openwrt-credentials \
  --namespace external-dns-openwrt \
  --from-literal=password=YOUR_PASSWORD
```

```yaml title="values.yaml"
provider:
  name: webhook
  webhook:
    image:
      repository: ghcr.io/lexfrei/external-dns-openwrt-webhook
      tag: latest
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
      - name: WEBHOOK_OPENWRT_SKIP_TLS_VERIFY
        value: "true"
    readinessProbe:
      httpGet:
        path: /readyz
        port: 8080
      timeoutSeconds: 10

registry: noop
policy: sync
terminationGracePeriodSeconds: 160
extraArgs:
  webhook-provider-read-timeout: 60s
  webhook-provider-write-timeout: 60s
sources:
  - service
domainFilters:
  - example.com
```

```bash
helm repo add external-dns https://kubernetes-sigs.github.io/external-dns/
helm upgrade --install external-dns-openwrt external-dns/external-dns \
  --version 1.24.0 \
  --namespace external-dns-openwrt \
  --values values.yaml
```

## 3. A record

```yaml title="service.yaml"
apiVersion: v1
kind: Service
metadata:
  name: demo
  annotations:
    external-dns.kubernetes.io/hostname: demo.example.com
spec:
  type: LoadBalancer
  selector:
    app: demo
  ports:
    - port: 80
```

```bash
kubectl apply --filename service.yaml
```

Once the Service has an address, external-dns creates the record on its next sync. On the router:

```sh
uci show dhcp | grep external_dns
nslookup demo.example.com 127.0.0.1
```

Delete the Service and the section disappears from the router.
