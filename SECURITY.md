# Security Policy

## Supported Versions

Security fixes are released for the latest version only.

## Reporting a Vulnerability

**Please do not report security vulnerabilities through public GitHub issues.**

Send an email to **<f@lex.la>** with:

- Description of the vulnerability
- Steps to reproduce
- Potential impact
- Suggested fix, if you have one

You will get an acknowledgment within 48 hours. Disclosure timing is coordinated with the reporter, and reporters are credited unless they prefer to stay anonymous.

## Security Considerations

- **The rpcd login is close to root.** rpcd grants access per config file, not per section. Write access to `dhcp` covers every dnsmasq and DHCP setting, including options that run scripts on the router. Store the password in a Kubernetes secret and do not reuse it.
- **Use HTTPS.** The password is sent to the router on every login. TLS verification is on by default; `WEBHOOK_OPENWRT_SKIP_TLS_VERIFY=true` removes protection against an attacker on the path between the cluster and the router.
- **The webhook API has no authentication.** It listens on `localhost:8888` by default so that only the external-dns container in the same pod can reach it. Do not bind it to another address.
- **Restrict network access.** The pod needs to reach the router's HTTP(S) port and nothing else on it.

## Security Features

- Request body size limit of 5 MB
- No credentials in logs
- Container image built `FROM scratch`, running as `nobody` (65534)
- Health and metrics endpoints served separately from the webhook API
