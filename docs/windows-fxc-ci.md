# Windows FXC pair in GitHub Actions

[Windows FXC pair](../.github/workflows/windows-fxc.yml) runs the [two-machine test](windows.md#test-two-windows-machines) on demand. A successful run requires two Windows machines. One compiles and links the CMake project under Strict LPAC with direct NUL access denied. The other processes two files in a single Microsoft-signed FXC invocation under offline Strict LPAC with native NUL access.

## Trust and scheduling

GitHub [warns against attaching general self-hosted runners to public repositories](https://docs.github.com/en/actions/reference/security/secure-use#hardening-for-self-hosted-runners). A runner executes workflow steps under the runner account, outside Chicken's sandbox. **Keep the runners disconnected until these restrictions are in place.** Use dedicated non-administrator accounts on isolated hosts without unrelated credentials. Prefer clean, short-lived runners.

1. Protect `main` and require review for workflow changes. Configure the [environment](https://docs.github.com/en/actions/how-tos/deploy/configure-and-manage-deployments/manage-environments) named `chicken-windows-fxc` with a required independent reviewer. Limit deployments to the `main` branch, prevent self-review and disable administrator bypass. No environment secrets are needed.
2. Create an organization [runner group](https://docs.github.com/en/enterprise-cloud@latest/actions/how-tos/manage-runners/self-hosted-runners/manage-access) named `chicken-windows-fxc`. Restrict it to this repository and **only** `Nullbytes-Ltd/Chicken/.github/workflows/windows-fxc.yml@refs/heads/main`. Check the effective workflow restriction before allowing this public repository. If the organization cannot restrict workflow access, keep the machines off the public repository and use the manual test. Labels alone do not control access.
3. Use exactly one runner for each role in that group. Keep the default `self-hosted`, `Windows` and `X64` labels and add just the role label below. Both runners need PowerShell 7, private connectivity and a user profile. Keep the Actions work directory separate from the SDK, staged files and keys.

| Runner label | Required LPAC probe | Role |
|---|---|---|
| `chicken-fxc-worker` | `native` | Host owner approves only `signed-fxc` for one job |
| `chicken-fxc-initiator` | `private` | The project must also receive access denied opening both NUL spellings |

## Stage a reviewed revision

Use the [two-machine setup](windows.md#test-two-windows-machines) under each runner's own account, through the SDK and FXC installation and capability checks. Leave the manual agent stopped. Keep a persistent initialized test pool on each machine with `mode` set to `strict`, `allow_busy` set to `false`, a free slot and sufficient credits. Each run uses the existing ledger and limits. Nothing in Actions installs software, resets credits, changes device permissions or edits the host policy.

Provision a dedicated test CA and separate [mTLS identities](hosts.md#connect-a-worker). Under `%APPDATA%\chicken\fxc-ci\identity` on each host, install `ca.pem`, `cert.pem` and `key.pem`. Protect them with account-specific permissions and keep the CA signing key off both hosts. The worker's server certificate must cover the worker's private IP. Use a client certificate on the initiator. Restrict the private listener to the intended initiator with existing host/network policy. The agent accepts mTLS connections, while the tool itself has no networking.

From a clean checkout of the exact reviewed `main` commit on both hosts, use the same Go version and previously cached modules. Replace the example address consistently. On the worker run

```powershell
./test/prepare-windows-fxc-ci.ps1 -Role worker -Peer https://10.0.0.8:7443 -AllowSignedFXC
```

On the initiator run

```powershell
./test/prepare-windows-fxc-ci.ps1 -Role initiator -Peer https://10.0.0.8:7443
```

Compare the displayed SDK image IDs. The [staging script](../test/prepare-windows-fxc-ci.ps1) pins the role, address and commit in a local test binary. It stages the CLI, probe and test under `%APPDATA%\chicken\fxc-ci\<commit>`. Stage each new reviewed revision before use. To revoke approval, stop the runner and retire that revision's folder. Keep the runner offline while replacing identities or updating its SDK.

## Run and interpret the test

Choose **Actions → Windows FXC pair → Run workflow → main**. A separate reviewer checks the commit and approves the environment. The GitHub-hosted gate checks [the review record](https://docs.github.com/en/rest/actions/workflow-runs#get-the-review-history-for-a-workflow-run) before scheduling both roles. Use a fresh dispatch for retries. Concurrent pairs are serialized. Ordinary pushes and pull requests cannot trigger the pair.

The Windows jobs have no repository permissions, checkout, third-party actions, uploaded logs or artifacts. They run only the staged test. The initiator waits up to six minutes for the worker listener, then the production client verifies the mTLS peer, SDK, native NUL, Strict controls, exact tool and argument pins before upload. A build is never retried automatically.

The worker exposes one operation through Chicken's agent transport. It uses the real pool, credit reservation and Windows Job Object. It checks a run-specific marker in the FXC output, drains the response and shuts down. Each test has a 15-minute deadline and an 18-minute Actions job timeout. A failure cancels the other job. A missing test, skip, stale output, rejected job or missing charge fails the pair. Raw errors can contain private paths and endpoints, so use the manual tests locally for diagnosis.

## Check transport locally with Docker

On a Linux host with Bash, Go, OpenSSL and Docker, run `bash test/docker-fxc.sh`. The existing Linux CI job runs this check too. Two unprivileged containers use separate disposable certificates on an internal network, with no published ports, a read-only filesystem, a 128 MiB memory limit, a half CPU and 32 processes per container. They exercise mTLS, framing, result validation and shutdown with synthetic data. No Windows keys are required. The Docker test cannot establish Windows LPAC behavior, NUL access, signed FXC execution or native host resource enforcement.
