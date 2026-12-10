# Certificate Manager (`aih.cert-manager`)

AI Home `command` capability plugin for unified local & external TLS certificate management:

- **Local Root CA**: Zero-dependency pure-Node RFC 5280 X.509 v3 RSA-2048 Root CA (`CN=AI Home Local Root CA`) with one-click OS trust installation (macOS Login Keychain / Windows CurrentUser Root store) and `.crt` download.
- **CA-Signed & Self-Signed SAN Certificates**: Issue browser-compliant (< 398 days, full `DNS` + `IP` SANs, `serverAuth` EKU) certificates for `127.0.0.1`, `localhost`, LAN IPs, or custom domains.
- **External Certificate Import**: Import existing PEM certificates + private keys (Let's Encrypt, cloud CA, corporate PKI) with cryptographic key-match validation and expiration tracking.
- **Remote Desktop Integration**: One-click deploy managed certificates directly to remote Apollo/Sunshine hosts so `https://127.0.0.1:47990` shows a trusted lock with zero browser warnings.

## Install & Enable

```sh
aih plugin install ./plugins/cert-manager --require-signed=false
aih plugin enable aih.cert-manager --accept-permissions
```
