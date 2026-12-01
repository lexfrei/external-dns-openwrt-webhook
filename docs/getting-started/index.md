# Getting Started

external-dns watches Kubernetes resources and sends the DNS records it wants to this webhook. The webhook turns them into dnsmasq sections on the router.

```mermaid
flowchart LR
    K8s[Kubernetes resources] --> ED[external-dns]
    ED --> WH[webhook sidecar]
    WH -->|ubus JSON-RPC| R[OpenWrt router]
    R --> DNS[dnsmasq]
```

1. Check the [Prerequisites](prerequisites.md).
2. Follow [Installation](installation.md), or take the short path in [Quick Start](quickstart.md).
