# Security policy

## Scope and boundaries

Tongtou Matrix runs local, offline demonstrations and verification. A passing
local check proves only that the supplied evidence satisfies published checks;
it does not confer external approval, production authorization, or a verified
login to any provider. The Web view is intended for loopback access with a
per-run capability token. Keep the terminal link private.

Do not put real credentials in demo input or issue reports. The redaction layer
is a defense in depth measure, not a substitute for credential rotation after
exposure. The `seats` command discovers local CLI candidates; a found binary
does not prove authentication, quota, or upstream routing.

## Reporting a vulnerability

Please use the repository's GitHub **Security → Report a vulnerability**
private reporting flow at
<https://github.com/tongtou-matrix/tongtou-matrix/security/advisories/new>.
Include affected version or commit, a minimal reproduction, impact, and a
suggested fix if available. Do not publish exploit details in a public issue
before maintainers have had a chance to triage and coordinate a fix.

For ordinary bugs without security impact, use GitHub Issues.
