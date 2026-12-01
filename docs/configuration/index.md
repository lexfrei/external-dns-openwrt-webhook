# Configuration

The webhook is configured through environment variables. Three are required:

| Variable | Description |
| --- | --- |
| `WEBHOOK_OPENWRT_HOST` | Router URL, for example `https://192.0.2.1` |
| `WEBHOOK_OPENWRT_USERNAME` | rpcd login name |
| `WEBHOOK_OPENWRT_PASSWORD` | rpcd login password |

- [Environment Variables](environment.md): the complete list.
- [Router Setup](openwrt.md): the ACL, the login and TLS on the router side.

Keep the password in a Kubernetes secret and reference it with `secretKeyRef`:

```yaml
env:
  - name: WEBHOOK_OPENWRT_PASSWORD
    valueFrom:
      secretKeyRef:
        name: openwrt-credentials
        key: password
```
