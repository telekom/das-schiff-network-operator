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
	"fmt"
	"strings"
	"sync"

	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"
)

// DefaultGratuitousARPAdminGroup is the Kubernetes group allowed to enable
// spec.acceptGratuitousARP unless another group list is configured.
const DefaultGratuitousARPAdminGroup = "system:masters"

var (
	garpAdminGroupsMu sync.RWMutex
	garpAdminGroups   = []string{DefaultGratuitousARPAdminGroup}
)

// SetGratuitousARPAdminGroups configures the Kubernetes user groups that may
// set spec.acceptGratuitousARP to true on a Layer2Attachment. An empty list
// rejects every opt-in (fail closed).
func SetGratuitousARPAdminGroups(groups []string) {
	cleaned := make([]string, 0, len(groups))
	for _, group := range groups {
		if group = strings.TrimSpace(group); group != "" {
			cleaned = append(cleaned, group)
		}
	}
	garpAdminGroupsMu.Lock()
	defer garpAdminGroupsMu.Unlock()
	garpAdminGroups = cleaned
}

func gratuitousARPAdminGroups() []string {
	garpAdminGroupsMu.RLock()
	defer garpAdminGroupsMu.RUnlock()
	return append([]string(nil), garpAdminGroups...)
}

func gratuitousARPRequested(r *Layer2Attachment) bool {
	return r.Spec.AcceptGratuitousARP != nil && *r.Spec.AcceptGratuitousARP
}

// authorizeGratuitousARP requires an authenticated administrator for the
// bridge-policy opt-in, so ordinary Layer2Attachment write permissions do not
// grant control over gratuitous ARP acceptance on a shared bridge.
func authorizeGratuitousARP(ctx context.Context) error {
	req, err := admission.RequestFromContext(ctx)
	if err != nil {
		return fmt.Errorf("spec.acceptGratuitousARP requires an administrator request: %w", err)
	}
	groups := gratuitousARPAdminGroups()
	for _, userGroup := range req.UserInfo.Groups {
		for _, allowed := range groups {
			if userGroup == allowed {
				return nil
			}
		}
	}
	return fmt.Errorf("spec.acceptGratuitousARP requires membership in an administrator group (%s); user %q is not authorized",
		strings.Join(groups, ", "), req.UserInfo.Username)
}
