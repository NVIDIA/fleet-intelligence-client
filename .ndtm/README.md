<!--
SPDX-FileCopyrightText: Copyright (c) 2026, NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# Run PR unit tests with NDTM

The NDTM check runs `go test ./...` on the pull request's head commit, including any new Go unit tests.

## Try it locally

[Deploy NDTM to kind](https://ndtm.docs.buildwithfern.com/ndtm/development/devspace). Assign the `local` Agent cluster to your NDTM Team. To use another cluster, assign it to the Team and set `spec.targetClusters.names` in the TestTask to that cluster's name.

Apply the worker resources to the selected Agent's Kubernetes context. On a single-cluster kind deployment, the Operator and Agent use the same context.

```sh
kubectl --context kind-ndtm-dev apply -f .ndtm/worker.yaml
```

[Configure ndtmctl](https://ndtm.docs.buildwithfern.com/ndtm/cli/quickstart) for your Operator URL and Team. Use your Team Member token to create the TestTask and trigger it with the number and full head SHA of a trusted PR.

```sh
ndtmctl testtask create -f .ndtm/fleet-unit-tests.yaml
PR_NUMBER=123
PR_SHA='replace-with-full-PR-head-SHA'
bash .ndtm/run-pr-tests.sh "$PR_NUMBER" "$PR_SHA"
```

The same script runs in GitHub Actions. It waits for the final execution status and prints the execution ID. Open that execution in the NDTM Dashboard for step logs. Repeat with a failing test to check that the execution reports failure.

## Enable the GitHub check

The workflow lives in `.github/workflows/ndtm-unit-tests.yml` and runs from `main`. Enable Actions on the fork if needed.

1. Give the `ndtm-pr` runner label to a dedicated runner that can reach your Operator and has `bash`, `jq`, and a matching `ndtmctl` version. Keep the runner isolated from unrelated jobs. For a public repository, use a disposable runner and require approval for workflows from outside collaborators.
2. In the GitHub `ndtm-pr` environment, restrict deployments to the `main` branch. Set the `NDTM_OPERATOR_URL` and `NDTM_TEAM` variables and the `NDTM_AUTH_TOKEN` secret. Use a CI account with Team Member access. If Team access is disabled on a local instance, omit `NDTM_TEAM`.
3. Before enabling automatic runs from public PRs, use an isolated worker with no sensitive workloads or credentials in the test namespace. Restrict test Pod egress to the DNS and download services needed for public checkout and Go modules. Use a network policy implementation that enforces those restrictions. The smoke test on a stock local kind cluster is for trusted code.
4. Open a PR against `main`, then push another commit. Confirm that each GitHub job shows its own execution ID and reports the corresponding test result. Once it works, you can make **NDTM PR unit tests** a required check.

The GitHub job sends only the PR number and head SHA to NDTM. Keep checkout and execution of PR code in the worker TestTask. If a newer push changes the PR ref before the worker fetches it, the older job fails with `PR head changed before checkout`. The push starts its own check.

## CLI E2E

Deploy the `fleet-cli-e2e` TestTask and its pytest image from the internal test repository. It builds the PR head and runs the complete CLI pytest directory on a dedicated staging worker. The pytest log includes results, failures and skips.

To run it manually, configure the CLI for the staging Operator and Team, then submit a reviewed PR head:

```sh
bash .ndtm/run-pr-tests.sh "$PR_NUMBER" "$PR_SHA" fleet-cli-e2e
```

In GitHub, create the `ndtm-cli-e2e` environment with required reviewers and a deployment branch policy for `main`. Set `NDTM_OPERATOR_URL`, `NDTM_TEAM`, and `NDTM_AUTH_TOKEN` for the staging Operator. Register a runner labeled `ndtm-cli-e2e` that can reach that Operator. Then set the repository Actions variable `NDTM_CLI_E2E_ENABLED` to `true`. The job only accepts PRs from branches in this repository. Review the triggering SHA before approving each run.
