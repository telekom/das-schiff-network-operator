/*
Copyright 2026.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package networkconnector

import (
	"context"

	"github.com/telekom/das-schiff-network-operator/api/internal/garpauth"
)

// DefaultGratuitousARPAdminGroup is the Kubernetes group allowed to enable
// spec.acceptGratuitousARP unless another group list is configured.
const DefaultGratuitousARPAdminGroup = garpauth.DefaultAdminGroup

// SetGratuitousARPAdminGroups configures the Kubernetes user groups that may
// set spec.acceptGratuitousARP to true on a Layer2Attachment. An empty list
// rejects every opt-in (fail closed).
func SetGratuitousARPAdminGroups(groups []string) {
	garpauth.SetAdminGroups(groups)
}

func gratuitousARPRequested(r *Layer2Attachment) bool {
	return r.Spec.AcceptGratuitousARP != nil && *r.Spec.AcceptGratuitousARP
}

// authorizeGratuitousARP requires an authenticated administrator for the
// bridge-policy opt-in, so ordinary Layer2Attachment write permissions do not
// grant control over gratuitous ARP acceptance on a shared bridge.
func authorizeGratuitousARP(ctx context.Context) error {
	return garpauth.Authorize(ctx, "spec.acceptGratuitousARP")
}
