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

// Package garpauth checks authorizations for gratuitous ARP opt-ins and bridge
// segment changes that are shared between the legacy and intent APIs.
package garpauth

import (
	"context"
	"fmt"
	"strings"
	"sync"

	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"
)

// DefaultAdminGroup is the Kubernetes group allowed to enable privileged
// gratuitous ARP settings unless another group list is configured.
const DefaultAdminGroup = "system:masters"

var (
	adminGroupsMu sync.RWMutex
	adminGroups   = []string{DefaultAdminGroup}
)

// SetAdminGroups configures the Kubernetes user groups that may perform
// privileged gratuitous ARP changes. An empty list rejects every request
// (fail closed).
func SetAdminGroups(groups []string) {
	cleaned := make([]string, 0, len(groups))
	for _, group := range groups {
		if group = strings.TrimSpace(group); group != "" {
			cleaned = append(cleaned, group)
		}
	}
	adminGroupsMu.Lock()
	defer adminGroupsMu.Unlock()
	adminGroups = cleaned
}

// Groups returns the configured administrator group list.
func Groups() []string {
	adminGroupsMu.RLock()
	defer adminGroupsMu.RUnlock()
	return append([]string(nil), adminGroups...)
}

// Authorize requires the admission request in ctx to come from a user in one
// of the configured administrator groups.
func Authorize(ctx context.Context, subject string) error {
	req, err := admission.RequestFromContext(ctx)
	if err != nil {
		return fmt.Errorf("%s requires an administrator request: %w", subject, err)
	}
	groups := Groups()
	for _, userGroup := range req.UserInfo.Groups {
		for _, allowed := range groups {
			if userGroup == allowed {
				return nil
			}
		}
	}
	return fmt.Errorf("%s requires membership in an administrator group (%s); user %q is not authorized",
		subject, strings.Join(groups, ", "), req.UserInfo.Username)
}
