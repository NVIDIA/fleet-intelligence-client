#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026, NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

if (( $# < 2 || $# > 3 )) || [[ ! $1 =~ ^[1-9][0-9]*$ || ! $2 =~ ^[0-9a-f]{40}$ ]]; then
  echo "Usage: bash .ndtm/run-pr-tests.sh <PR number> <full head SHA> [TestTask]" >&2
  exit 2
fi
pr_number=$1
pr_sha=$2
testtask=${3:-fleet-unit-tests}
case "$testtask" in
  fleet-unit-tests) wait_seconds=1200 ;;
  fleet-cli-e2e) wait_seconds=3000 ;;
  *) echo "Unsupported TestTask: $testtask" >&2; exit 2 ;;
esac
: "${NDTM_OPERATOR_URL:?Set NDTM_OPERATOR_URL to the NDTM Operator API address}"
: "${NDTM_AUTH_TOKEN:?Set NDTM_AUTH_TOKEN to an NDTM API token}"
if ! command -v jq >/dev/null; then
  echo "jq is required to read NDTM execution status" >&2
  exit 2
fi

submission=$(ndtmctl testtask trigger "$testtask" -n fleet-ci \
  -p "pr-number=$pr_number" -p "commit=$pr_sha")
if [[ ! $submission =~ ^Execution\ ([0-9a-f-]{36})\ accepted$ ]]; then
  printf 'Unexpected NDTM submission response: %s\n' "$submission" >&2
  exit 1
fi
execution_id=${BASH_REMATCH[1]}
echo "NDTM execution $execution_id for PR #$pr_number at $pr_sha"
if [[ -n ${GITHUB_STEP_SUMMARY:-} ]]; then
  printf 'NDTM execution ID: `%s`\n' "$execution_id" >> "$GITHUB_STEP_SUMMARY"
fi

cancel_execution() {
  ndtmctl execution cancel "$execution_id" || true
}
trap 'cancel_execution; exit 130' INT
trap 'cancel_execution; exit 143' TERM

deadline=$((SECONDS + wait_seconds))
while (( SECONDS < deadline )); do
  if execution=$(ndtmctl execution get "$execution_id" -o json) &&
     status=$(jq -er '.status' <<< "$execution"); then
    echo "NDTM execution $execution_id: $status"
    case "$status" in
      Succeeded) exit 0 ;;
      Failed|Cancelled)
        jq '{id, status, targets}' <<< "$execution"
        exit 1
        ;;
    esac
  else
    echo "Could not read execution $execution_id; retrying" >&2
  fi
  sleep 10
done

echo "Timed out waiting for NDTM execution $execution_id" >&2
cancel_execution
exit 1
