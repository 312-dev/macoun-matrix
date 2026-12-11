# open-madrid-anisette

An anisette provider for macoun-matrix (see [docs/provider-contract.md](../../docs/provider-contract.md))
that mints Mac-flavor anisette with [Open Madrid](https://github.com/fenleon/open-madrid)'s
clean-room ClearADI (Apache-2.0) instead of AOSKit. AOSKit returns no anisette on macOS 27
(`-45070`), so the relay's `/anisette` fails there while its `/validation-data` still works.
Run this next to the relay and point the bridge's anisette at it; NAC keeps coming from the
relay.

It serves:

- `GET /health`: no auth, JSON, `200` or `503` with the last provisioning error.
- `GET /anisette`: bearer token, JSON of header name to value: `X-Apple-I-Client-Time`,
  `X-Apple-I-TimeZone`, `X-Apple-Locale`, `X-Apple-I-MD-RINFO`, `X-Mme-Device-Id`,
  `X-Apple-I-MD`, `X-Apple-I-MD-M`, `X-Mme-Client-Info`, `X-Apple-I-MD-LU`, and
  `X-Apple-SRL-NO` when `OMA_SERIAL` is set.

It does not serve `/validation-data`.

On the first `/anisette` call it provisions a machine with Apple (GSA lookup, start and
finish provisioning) and keeps the result in the state directory; later calls derive the
one-time password locally. Deleting `provisioned.json` and `keychain-id` makes a new machine,
which Apple treats as a new device (expect 2FA on the next login).

## Build

JDK 21. Open Madrid comes from JitPack, pinned in `build.gradle.kts`.

```bash
./gradlew installDist
# -> build/install/open-madrid-anisette/bin/open-madrid-anisette
```

## Run

```bash
STATE=<state-dir>; mkdir -p "$STATE"; chmod 700 "$STATE"
openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:prime256v1 -nodes \
  -keyout "$STATE/key.pem" -out "$STATE/cert.pem" -days 3650 -subj /CN=open-madrid-anisette
chmod 600 "$STATE/key.pem"

OMA_STATE_DIR="$STATE" OMA_LISTEN=127.0.0.1:5002 \
OMA_SERIAL="$(ioreg -rd1 -c IOPlatformExpertDevice | awk -F'"' '/IOPlatformSerialNumber/{print $4}')" \
  build/install/open-madrid-anisette/bin/open-madrid-anisette
```

| Variable | Meaning |
|---|---|
| `OMA_STATE_DIR` | Required. Token, provisioning state, and by default the TLS files. |
| `OMA_LISTEN` | `host:port`, default `127.0.0.1:5002`. Bind to a private address only. |
| `OMA_CERT`, `OMA_KEY` | PEM certificate and unencrypted PKCS#8 key; default `cert.pem` and `key.pem` in the state directory. |
| `OMA_PRODUCT`, `OMA_OS_VERSION`, `OMA_OS_BUILD` | The device claimed in `X-Mme-Client-Info`. Default to this Mac (`sysctl hw.model`, `sw_vers`); they must match the bridge's hardware key. |
| `OMA_SERIAL` | Optional serial sent as `X-Apple-I-SRL-NO` while provisioning and returned as `X-Apple-SRL-NO`. |

The bearer token is created in `<state-dir>/token` (mode 0600) on first start and never logged.
The log shows the certificate's SHA-256 and, per request, header names and value lengths only.

Bridge environment:

| Variable | Value |
|---|---|
| `MACOUN_ANISETTE_PROVIDER_URL` | `https://<address>:5002` |
| `MACOUN_ANISETTE_PROVIDER_TOKEN` | the contents of `<state-dir>/token` |
| `MACOUN_ANISETTE_PROVIDER_CERT_FP` | `openssl x509 -in <state-dir>/cert.pem -outform der \| shasum -a 256` |

The bridge sends its own `X-Mme-Client-Info` to Apple, not the provider's, so it needs the
`Mac OS X;` client-info patch in `scripts/macoun-prepare-rustpush.sh`.
