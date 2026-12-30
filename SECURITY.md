# Security policy

SEAN is an early-stage self-hosted project. Security reports are taken seriously, and responsible disclosure is appreciated.

## Supported versions

| Version | Supported |
| --- | --- |
| `v1.2.x` (latest release) | Best-effort security fixes |
| Older releases / `main` | May receive fixes, but no guarantee |

## Reporting a vulnerability

**Please do not open a public issue for a suspected vulnerability.**

Email **leo@leosindustry.com** with:

- the affected version and deployment mode (Docker, binary, source),
- a short description of the issue and its impact,
- minimal reproduction steps or a proof of concept,
- any suggested fix or mitigation.

Do not include live API keys, credentials or production data. If you need to share sensitive material, say so in your first email and we can arrange a safer channel.

This is a small, single-maintainer project, so responses are best-effort. You will receive an acknowledgement when possible, and we will coordinate disclosure timing with you. There is no bug bounty program.

## Good-faith research

We will not pursue action against good-faith security research that stays within these boundaries:

- test only against your own local or self-hosted SEAN instance, not someone else's deployment;
- avoid privacy violations, data destruction, service disruption and social engineering;
- do not access, modify or exfiltrate data that is not yours;
- give us a reasonable opportunity to fix the issue before public disclosure.

## Scope

In scope: the SEAN server (HTTP/MCP API, authentication, ACL and role enforcement, admin console, file import, Python worker) and the release artifacts in this repository.

Out of scope: vulnerabilities in dependencies (report them upstream, but a heads-up is welcome), findings requiring a compromised host or stolen credentials, missing hardening headers without a demonstrated impact, and reports produced only by automated scanners without validation.

