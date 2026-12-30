# Licensing FAQ

> Last updated: 2026-12-30. **This is a plain-language summary, not legal advice.** The controlling documents are [LICENSE](../LICENSE) and [COMMERCIAL.md](../COMMERCIAL.md). If you are making a commercial or redistribution decision, consult your legal team.

## What license is SEAN under?

SEAN is licensed under the **GNU Affero General Public License, version 3 or (at your option) any later version (AGPL-3.0-or-later)**. The full text is in [LICENSE](../LICENSE). [COMMERCIAL.md](../COMMERCIAL.md) records the project's commercial-licensing contact. Third-party components keep their own licenses; see the License section of the [README](../README.md#license), `go.mod` and `requirements.txt`.

## What does AGPL mean in one paragraph?

AGPL is a copyleft license with a network clause. In broad terms: if you modify SEAN and distribute it, or make a modified version available to users over a network, you must offer those users the corresponding source code under AGPL and keep the required notices. AGPL is stricter than GPL in that offering a modified version as a network service can trigger source-sharing obligations even when you never ship a binary. This is a simplification; read the license or ask counsel.

## Can my company use SEAN internally?

Using SEAN internally is the intended open-source use. Running the unmodified program on your own infrastructure does not, by itself, require you to publish your own applications. Things get more involved if you modify SEAN or combine it with other code and let users interact with the modified version over a network — see the next questions.

## Do we have to open-source our knowledge, prompts or agent configuration?

The AGPL covers the SEAN program. Your knowledge entries, source documents, prompts and agent configuration are not automatically licensed under AGPL simply because you store or use them with SEAN. However, whether a particular integration, plugin or modified deployment is a derivative work — and what that means for the combined work — is fact-specific. Neither this page nor the project can give you a legal opinion on your setup.

## If we modify SEAN only for internal use, must we publish our changes?

AGPL Section 13 applies when users interact with a modified version over a network. Employees and contractors can count as users in some readings, so “internal only” is not a reliable rule of thumb. If you do not distribute or provide network access to a modified version, the obligation may not arise; if you do, you may need to offer the corresponding source. Talk to your counsel about your actual deployment.

## Can we build a closed-source product around SEAN?

If your use cannot comply with the AGPL obligations — for example, closed-source integration or proprietary redistribution — you need a separate commercial license. Contact the maintainer using the address in [COMMERCIAL.md](../COMMERCIAL.md).

## Can we offer SEAN as a hosted service to customers?

[COMMERCIAL.md](../COMMERCIAL.md) states that commercial use which cannot comply with AGPL obligations — including **offering SEAN as a hosted service without releasing the corresponding source** — requires a separate commercial license. If you plan to operate SEAN for third-party customers, talk to us before launch and have counsel review the plan.

## What does the commercial license cover, and what does it cost?

The commercial license is a separate agreement for use cases that cannot comply with AGPL. Scope, pricing and terms are handled directly; there is no public price list. Email the contact in [COMMERCIAL.md](../COMMERCIAL.md) with your company, intended deployment and why AGPL does not fit.

## We still want to contribute. Can we?

Yes. Issues, documentation, integration examples and pull requests are welcome; see [Contributing](../README.md#contributing). If your employer needs to approve open-source contributions, check your internal policy first. For substantial contributions where licensing or ownership needs to be clarified, raise it in the pull request or contact the maintainer before you invest the work.

## What about third-party dependencies?

Third-party Go modules and Python packages keep their own licenses; they are not covered by SEAN's AGPL license. If you redistribute a build or a derivative work, review `go.mod`, `requirements.txt` and the notices they require. The repository's CI and dependency files are the starting point, not a legal clearance.

## Who do I contact?

Commercial licensing: **leo@leosindustry.com** (see [COMMERCIAL.md](../COMMERCIAL.md)). For ordinary bugs and usage questions, use GitHub Issues or Discussions instead of emailing the licensing contact.

---

*See also: [Status and limitations](status.md) · [Compare](compare.md) · [中文版](licensing-faq.zh-CN.md)*
