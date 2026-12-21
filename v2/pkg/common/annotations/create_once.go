// Copyright (c) Microsoft Corporation.
// Licensed under the MIT License.

package annotations

const (
	// CreateOnce opts an ARM resource into a single persisted initial PUT attempt.
	// Once reserved, reconciliation observes the resource and never replaces it.
	CreateOnce = "serviceoperator.azure.com/create-once"
	// CreateOnceAttempt records the resource UID before the initial ARM PUT.
	// It must never be removed to retry an ambiguous allocation automatically.
	CreateOnceAttempt = "serviceoperator.azure.com/create-once-attempt"
)
