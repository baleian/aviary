#!/usr/bin/env bash
# Run the test as a separate pod with the Supervisor's Substrate identity.
# No database, encryption key or Kubernetes API credentials are mounted.
set -euo pipefail
cluster=$1
dir=$2
image="aviary-restore:${cluster}"
k=(kubectl --context "kind-$cluster" --namespace aviary-system)
"${k[@]}" --namespace aviary-e2e get deployment mock-llm >/dev/null
# These actors have no Aviary session and therefore no gateway access.
# Mount the same mock model image in the sandbox for loopback requests.
registry=$("${k[@]}" --namespace registry get service registry -o jsonpath='{.spec.clusterIP}'):5000
ctr=(docker exec "$cluster-control-plane" ctr --namespace k8s.io images)
model="$registry/aviary-mock-llm:dev"
"${ctr[@]}" tag --force docker.io/library/aviary-mock-llm:dev "$model" >/dev/null
"${ctr[@]}" push --plain-http "$model" >/dev/null
digest=$("${ctr[@]}" ls name=="$model" | awk 'NR == 2 { print $3 }')
test -n "$digest"
docker build --tag "$image" --file - "$dir" <<'DOCKER'
FROM scratch
COPY sandbox.test /sandbox.test
USER 65532
ENTRYPOINT ["/sandbox.test","-test.run=^TestSubstrateRestore$","-test.v","-test.timeout=9m"]
DOCKER
kind load docker-image "$image" --name "$cluster"

# The API network policy selects the Supervisor labels. A Job owns the
# pod, and the unsatisfied readiness gate keeps it out of the Service.
job=$("${k[@]}" get deployment aviary-supervisor -o json |
    jq --arg image "$image" --arg harness "$3" --arg model "localhost:5001/aviary-mock-llm@$digest" '
    .spec.template as $template | $template.spec as $spec |
    $spec.containers[0] as $supervisor |
    {apiVersion:"batch/v1",kind:"Job",metadata:{generateName:"restore-"},
    spec:{backoffLimit:0,activeDeadlineSeconds:600,template:{
        metadata:{labels:$template.metadata.labels},
        spec:{restartPolicy:"Never",readinessGates:[{conditionType:"aviary.io/restore-test"}],
        serviceAccountName:$spec.serviceAccountName,automountServiceAccountToken:false,
        securityContext:$spec.securityContext,
        containers:[{
            name:"restore",image:$image,imagePullPolicy:"Never",
            securityContext:$supervisor.securityContext,
            env:([$supervisor.env[] | select(.name | test("^AVIARY_(HARNESSES|RUNNER_IMAGE|SANDBOX_POOL|SUBSTRATE_(API|AUTHORITY|TOKEN_FILE|CA_FILE|ROUTER|ROUTER_NAME|IDENTITY_FILE))$"))]
                 + [{name:"AVIARY_TEST_RESTORE",value:$model},{name:"AVIARY_TEST_HARNESS",value:$harness}]),
            volumeMounts:[$supervisor.volumeMounts[] | select(.mountPath | startswith("/var/run/substrate/"))]
        }],
        volumes:[$spec.volumes[] | select(.name=="substrate-token" or .name=="servicedns" or .name=="podidentity") |
            if .name=="servicedns" then .projected.sources |= map(select(.clusterTrustBundle)) else . end]
    }}}}' | "${k[@]}" create -f - -o name)
trap '"${k[@]}" delete "$job" --wait=false' EXIT
"${k[@]}" logs -f --pod-running-timeout=90s "$job" | tee "$dir/restore.log"
grep -q '^--- PASS: TestSubstrateRestore ' "$dir/restore.log"
"${k[@]}" wait --for=condition=Complete "$job" --timeout=20s
