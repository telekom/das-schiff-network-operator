/*
Copyright 2027.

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

package agent_cra_vsr //nolint:revive

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"k8s.io/client-go/util/workqueue"
	ctrl "sigs.k8s.io/controller-runtime"

	"github.com/telekom/das-schiff-network-operator/pkg/healthcheck"
)

func TestWatchSession(t *testing.T) {
	t.Setenv(healthcheck.NodenameEnv, "node1")
	queue := workqueue.NewTypedRateLimitingQueue(workqueue.DefaultTypedControllerRateLimiter[ctrl.Request]())
	defer queue.ShutDown()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	lost := make(chan struct{}, 1)
	r := &NodeNetworkConfigReconciler{SessionLost: lost}
	require.NoError(t, r.watchSession(ctx, queue))

	lost <- struct{}{}
	require.Eventually(t, func() bool { return queue.Len() == 1 }, 5*time.Second, 50*time.Millisecond)
	request, _ := queue.Get()
	require.Equal(t, "node1", request.Name)
}
