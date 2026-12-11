package dockerhost

import (
	"context"
	"errors"
	"testing"

	"github.com/go-logr/logr"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

func TestDesiredReplicas(t *testing.T) {
	max := int64(3)
	tests := []struct {
		name                 string
		current, min         int64
		max                  *int64
		qos, queued, running int
		want                 int64
	}{
		{"below threshold", 1, 1, &max, 10, 29, 10, 1},
		{"triple qos scales up", 1, 1, &max, 10, 30, 10, 2},
		{"clamped to max", 1, 1, &max, 10, 100, 10, 3},
		{"holds while running", 2, 1, &max, 10, 0, 4, 2},
		{"holds while queued below threshold", 2, 1, &max, 10, 5, 10, 2},
		{"scales down when idle", 3, 1, &max, 10, 0, 0, 1},
		{"unbounded max", 1, 1, nil, 10, 60, 10, 3},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := desiredReplicas(tt.current, tt.min, tt.max, tt.qos, 3, tt.queued, tt.running); got != tt.want {
				t.Errorf("got %d want %d", got, tt.want)
			}
		})
	}
}

func TestScaleLimit(t *testing.T) {
	if got := scaleLimit(10, 2, 1); got != 20 {
		t.Errorf("got %d", got)
	}
	if got := scaleLimit(10, 0, 1); got != 0 {
		t.Errorf("got %d", got)
	}
	if got := scaleLimit(10, 1, 2); got != 5 {
		t.Errorf("got %d", got)
	}
	if got := scaleLimit(1, 1, 2); got != 1 {
		t.Errorf("got %d", got)
	}
	if got := scaleLimit(10, 3, 0); got != 30 {
		t.Errorf("got %d", got)
	}
}

func TestDesiredReplicasMultiplier(t *testing.T) {
	max := int64(5)
	if got := desiredReplicas(1, 1, &max, 10, 2, 20, 10); got != 2 {
		t.Errorf("got %d want 2", got)
	}
	if got := desiredReplicas(1, 1, &max, 10, 0, 100, 10); got != 1 {
		t.Errorf("got %d want 1", got)
	}
}

func TestDesiredReplicasMaxReductionWhileRunning(t *testing.T) {
	max := int64(2)
	if got := desiredReplicas(4, 1, &max, 10, 1, 0, 3); got != 4 {
		t.Errorf("running builds: got %d want 4", got)
	}
	if got := desiredReplicas(4, 1, &max, 10, 1, 0, 0); got != 1 {
		t.Errorf("idle: got %d want 1", got)
	}
}

func TestScaleForQueueTransientGetErrorKeepsCapacity(t *testing.T) {
	cl := fake.NewClientBuilder().WithInterceptorFuncs(interceptor.Funcs{
		Get: func(_ context.Context, _ client.WithWatch, _ client.ObjectKey, _ client.Object, _ ...client.GetOption) error {
			return errors.New("boom")
		},
	}).Build()
	d := &DockerHost{Client: cl, Log: logr.Discard(), ScaleName: "dh", DockerHostNamespace: "ns"}
	d.readyHosts.Store(2)
	d.minHosts.Store(1)
	if err := d.ScaleForQueue(context.Background(), 10, 5, 0); err == nil {
		t.Fatal("expected error")
	}
	if got := d.EffectiveQoS(10); got != 20 {
		t.Errorf("capacity should be kept, got %d", got)
	}
}

func TestScaleForQueueNotFoundClearsCapacity(t *testing.T) {
	cl := fake.NewClientBuilder().WithInterceptorFuncs(interceptor.Funcs{
		Get: func(_ context.Context, _ client.WithWatch, key client.ObjectKey, _ client.Object, _ ...client.GetOption) error {
			return apierrors.NewNotFound(schema.GroupResource{}, key.Name)
		},
	}).Build()
	d := &DockerHost{Client: cl, Log: logr.Discard(), ScaleName: "dh", DockerHostNamespace: "ns"}
	d.readyHosts.Store(2)
	d.minHosts.Store(1)
	if err := d.ScaleForQueue(context.Background(), 10, 5, 0); err != nil {
		t.Fatal(err)
	}
	if got := d.EffectiveQoS(10); got != 10 {
		t.Errorf("capacity should be cleared, got %d", got)
	}
}
