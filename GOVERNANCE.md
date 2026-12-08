# Governance

opsllama has a single maintainer, Thiago Gonzaga
([@devops-thiago](https://github.com/devops-thiago)), who makes the final
decision on changes, releases and the roadmap. The repository belongs to the
[opsllama](https://github.com/opsllama) GitHub organization.

## How decisions are made

Changes are proposed in public, as an issue, a discussion or a pull request.
For anything larger than a small fix, open an issue first so the approach can
be agreed before code is written. [CONTRIBUTING.md](CONTRIBUTING.md) lists what
a pull request needs before it can be merged.

The maintainer decides whether a change is accepted, which milestone it belongs
to and when a release is cut, and writes the reason on the issue or pull
request. Planned work is tracked in the
[milestones](https://github.com/opsllama/opsllama/milestones), summarized in
[docs/ROADMAP.md](docs/ROADMAP.md).

A pull request needs the required CI checks to pass and an approving review
from a code owner, as the `main` branch ruleset enforces. GitHub does not let
an author approve their own pull request, so while the project has one
maintainer, the maintainer's own pull requests are merged with the
repository-admin bypass once the same checks pass. Automated reviews
(ThrillhouseBot, SonarQube, CodeQL) inform that review; when one of them
disagrees with the maintainer's decision, the maintainer records the reason on
the pull request.

If you disagree with a decision, say so on the issue or pull request and explain
why. The maintainer can reopen or change a decision when new information comes
up. Security reports are the exception: they are handled privately, as
[SECURITY.md](SECURITY.md) describes, until a fix is released.

## Roles

| Role | Who | Responsibilities |
|------|-----|------------------|
| Maintainer | @devops-thiago | Triage issues and discussions, review and merge pull requests, keep CI, dependencies and the docs working, set the roadmap |
| Release manager | @devops-thiago | Review and merge the release-please pull request, and check that the release workflows publish and sign every artifact, following [docs/RELEASING.md](docs/RELEASING.md) |
| Security contact | @devops-thiago | Receive private vulnerability reports and handle them as [SECURITY.md](SECURITY.md) describes |
| Code owner | @devops-thiago | Required reviewer for every pull request (see [.github/CODEOWNERS](.github/CODEOWNERS)) |
| Organization owner | @devops-thiago, @geliop | Administer the opsllama organization, its repositories, the release GitHub App and its secrets |
| Contributor | Anyone | Open issues, discussions and pull requests that follow [CONTRIBUTING.md](CONTRIBUTING.md), with each commit signed off under the Developer Certificate of Origin |

## Adding maintainers

The project has one maintainer today, so its bus factor is 1. Co-maintainers
are welcome. A contributor with a record of accepted pull requests and useful
reviews can ask to become one, or the maintainer may invite them. A new
maintainer is added to this file and to `CODEOWNERS` in a pull request, and
gets write access to the repository.

## Continuity

The project must be able to keep handling issues, merging pull requests and
publishing releases if the maintainer can no longer do so.

- [@geliop](https://github.com/geliop) is a second owner of the opsllama
  organization. An organization owner can manage every repository in it,
  change who has access, and merge, release or transfer the project without
  any action from the maintainer.
- If the maintainer decides to step down, they add a new maintainer or hand the
  organization to the other owner directly.
- Releases do not depend on a private key held by one person. Images,
  binaries and the Helm chart are signed with keyless cosign using the GitHub
  Actions OIDC identity, so there is no signing key to hand over. The release
  workflows authenticate as the organization's `opsllama-release` GitHub App,
  whose private key any organization owner can regenerate.
- Everything needed to build, test and release is in this repository and runs
  in GitHub Actions.
