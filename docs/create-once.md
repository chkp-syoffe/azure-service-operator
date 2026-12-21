# Single-attempt ARM allocation

This v2.19 maintenance fork adds two annotations:

* `serviceoperator.azure.com/create-once: "true"` requests a single initial ARM PUT attempt.
* `serviceoperator.azure.com/create-once-attempt: <Kubernetes UID>` is persisted by ASO before that PUT.

The second annotation is a durable reservation, not proof that Azure accepted
the request. Optimistic locking prevents concurrent reconciles from reserving
two writes. SDK retries are disabled for the reserved PUT. Once reserved, all
future create/update reconciles observe the existing ARM resource. Persisted
LRO tokens may still be polled; a missing Azure resource produces the existing
AzureResourceNotFound condition and never a replacement PUT. The reservation
remains effective even if the opt-in annotation is later removed. Admission
rejects removing/changing the reservation on an existing CR.

Use an explicit `reconcile-policy: manage` on the CR to retain normal Azure
DELETE behavior and override namespace/global policies. `skip` still prevents
creation; `detach-on-delete` still bypasses Azure deletion. This feature does
not override either policy's semantics. Workload Identity is unchanged.

## Availability tradeoff

A crash after persisting the reservation but before the request, or an ambiguous
write failure, can leave the allocation uncreated. The controller deliberately
does not retry the PUT. Operator investigation is required. Do not clear the
reservation to retry: a delayed original request could still complete. This is
a fail-closed allocation safeguard, not an exactly-once Azure transaction or a
qualified recovery workflow. It does not support modifying an existing ARM
resource after the initial request. Use only for fresh, immutable allocations.

## Evidence and rollout gate

Affected package tests cover durable reservation, concurrent stale writes,
restarts, immutable reservation admission, a retryable HTTP 503 producing one
PUT, and repeated missing-resource GETs producing no PUT. These use the real
ARM client against a local HTTPS server; they are not Azure service acceptance.

Before deployment, build/pin this fork's controller image and verify real ASO
and Azure provisioning, allocation-to-observation handover, controller restarts,
resource loss with the CR retained, policy precedence and ordered deletion on
non-serving test resources. Record controller/image versions, policies and
request timestamps. Verify the fail-closed availability limitation is accepted.
No production rollout or real Azure resource mutation was performed here.
