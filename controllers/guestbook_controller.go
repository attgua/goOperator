/*
Copyright 2022.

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

package controllers

import (
	"context"
	"fmt"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/intstr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/predicate"

	webappv1 "kubecon/api/v1"
)

const (
	frontendImage = "us-docker.pkg.dev/google-samples/containers/gke/gb-frontend:v5"
	frontendPort  = 80
	redisImage    = "redis:7-alpine"
	redisPort     = 6379
)

// GuestBookReconciler reconciles a GuestBook object
type GuestBookReconciler struct {
	client.Client
	Scheme *runtime.Scheme
}

//+kubebuilder:rbac:groups=webapp.attgua.dev,resources=guestbooks,verbs=get;list;watch
//+kubebuilder:rbac:groups=webapp.attgua.dev,resources=guestbooks/status,verbs=get;update;patch
//+kubebuilder:rbac:groups=webapp.attgua.dev,resources=guestbooks/finalizers,verbs=update
//+kubebuilder:rbac:groups=apps,resources=deployments,verbs=get;list;watch;create;update
//+kubebuilder:rbac:groups="",resources=services,verbs=get;list;watch;create;update

// Reconcile creates or corrects the Redis and frontend objects of a GuestBook,
// then reports their state in its status. Deletion needs no code: children have
// an owner reference, so Kubernetes garbage-collects them with the GuestBook.
func (r *GuestBookReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var gb webappv1.GuestBook
	if err := r.Get(ctx, req.NamespacedName, &gb); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}

	before := gb.DeepCopy()
	ready, reconcileErr := r.reconcileChildren(ctx, &gb)

	condition := metav1.Condition{
		Type:               webappv1.ConditionReady,
		ObservedGeneration: gb.Generation,
	}
	switch {
	case reconcileErr != nil:
		condition.Status = metav1.ConditionFalse
		condition.Reason = "ReconcileFailed"
		condition.Message = reconcileErr.Error()
	case !ready:
		condition.Status = metav1.ConditionFalse
		condition.Reason = "DeploymentsNotAvailable"
		condition.Message = "Waiting for Redis and the frontend to become available"
	default:
		condition.Status = metav1.ConditionTrue
		condition.Reason = "DeploymentsAvailable"
		condition.Message = "Redis and the frontend are available"
	}
	meta.SetStatusCondition(&gb.Status.Conditions, condition)

	if !equality.Semantic.DeepEqual(before.Status, gb.Status) {
		// A patch, unlike an update, does not conflict when the cache is slightly stale.
		if err := r.Status().Patch(ctx, &gb, client.MergeFrom(before)); err != nil && reconcileErr == nil {
			return ctrl.Result{}, err
		}
	}
	return ctrl.Result{}, reconcileErr
}

// reconcileChildren reports whether both Deployments are available.
func (r *GuestBookReconciler) reconcileChildren(ctx context.Context, gb *webappv1.GuestBook) (bool, error) {
	redisName := gb.Spec.RedisName
	if redisName == "" {
		redisName = gb.Name + "-redis"
	}
	frontendName := gb.Name + "-frontend"

	// Redis has no replication here, so it always runs as a single replica.
	one := int32(1)
	redis, err := r.reconcileDeployment(ctx, gb, redisName, "redis", &one, func(c *corev1.Container) {
		c.Image = redisImage
		c.Ports = []corev1.ContainerPort{{Name: "redis", ContainerPort: redisPort, Protocol: corev1.ProtocolTCP}}
	})
	if err != nil {
		return false, err
	}
	if err := r.reconcileService(ctx, gb, redisName, "redis", redisPort, redisPort); err != nil {
		return false, err
	}

	frontend, err := r.reconcileDeployment(ctx, gb, frontendName, "frontend", gb.Spec.FrontEnd.Replicas, func(c *corev1.Container) {
		c.Image = frontendImage
		c.Resources = gb.Spec.FrontEnd.Resources
		c.Ports = []corev1.ContainerPort{{Name: "http", ContainerPort: frontendPort, Protocol: corev1.ProtocolTCP}}
		c.Env = []corev1.EnvVar{
			{Name: "GET_HOSTS_FROM", Value: "env"},
			{Name: "REDIS_LEADER_SERVICE_HOST", Value: redisName},
			{Name: "REDIS_FOLLOWER_SERVICE_HOST", Value: redisName},
		}
	})
	if err != nil {
		return false, err
	}
	if err := r.reconcileService(ctx, gb, frontendName, "frontend", gb.Spec.FrontEnd.ServingPort, frontendPort); err != nil {
		return false, err
	}

	gb.Status.URL = fmt.Sprintf("http://%s.%s.svc:%d", frontendName, gb.Namespace, gb.Spec.FrontEnd.ServingPort)
	return isAvailable(redis) && isAvailable(frontend), nil
}

func (r *GuestBookReconciler) reconcileDeployment(
	ctx context.Context, gb *webappv1.GuestBook, name, component string, replicas *int32, configure func(*corev1.Container),
) (*appsv1.Deployment, error) {
	deployment := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: gb.Namespace}}
	err := r.createOrUpdate(ctx, gb, deployment, func() {
		labels := labelsFor(gb, component)
		deployment.Labels = labels
		deployment.Spec.Replicas = replicas
		deployment.Spec.Selector = &metav1.LabelSelector{MatchLabels: labels}
		deployment.Spec.Template.Labels = labels

		// Change only the fields this operator manages: replacing the whole
		// container would drop API server defaults and cause an update every time.
		podSpec := &deployment.Spec.Template.Spec
		if len(podSpec.Containers) != 1 {
			podSpec.Containers = make([]corev1.Container, 1)
		}
		podSpec.Containers[0].Name = component
		configure(&podSpec.Containers[0])
	})
	return deployment, err
}

func (r *GuestBookReconciler) reconcileService(
	ctx context.Context, gb *webappv1.GuestBook, name, component string, port, targetPort int32,
) error {
	service := &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: gb.Namespace}}
	return r.createOrUpdate(ctx, gb, service, func() {
		labels := labelsFor(gb, component)
		service.Labels = labels
		service.Spec.Selector = labels
		if len(service.Spec.Ports) != 1 {
			service.Spec.Ports = make([]corev1.ServicePort, 1)
		}
		service.Spec.Ports[0].Name = component
		service.Spec.Ports[0].Port = port
		service.Spec.Ports[0].Protocol = corev1.ProtocolTCP
		service.Spec.Ports[0].TargetPort = intstr.FromInt32(targetPort)
	})
}

// createOrUpdate applies mutate to obj and makes gb its owner. It refuses to
// take over an existing object that this GuestBook does not own.
func (r *GuestBookReconciler) createOrUpdate(
	ctx context.Context, gb *webappv1.GuestBook, obj client.Object, mutate func(),
) error {
	result, err := controllerutil.CreateOrUpdate(ctx, r.Client, obj, func() error {
		exists := obj.GetResourceVersion() != ""
		if exists && !metav1.IsControlledBy(obj, gb) {
			return fmt.Errorf("it already exists and is not owned by GuestBook %q", gb.Name)
		}
		mutate()
		return controllerutil.SetControllerReference(gb, obj, r.Scheme)
	})
	if err != nil {
		return fmt.Errorf("reconciling %T %q: %w", obj, obj.GetName(), err)
	}
	if result != controllerutil.OperationResultNone {
		log.FromContext(ctx).Info("Reconciled child", "type", fmt.Sprintf("%T", obj), "name", obj.GetName(), "result", result)
	}
	return nil
}

func labelsFor(gb *webappv1.GuestBook, component string) map[string]string {
	return map[string]string{
		"app.kubernetes.io/name":       "guestbook",
		"app.kubernetes.io/instance":   gb.Name,
		"app.kubernetes.io/component":  component,
		"app.kubernetes.io/managed-by": "gooperator",
	}
}

// isAvailable ignores a status that refers to an older spec.
func isAvailable(d *appsv1.Deployment) bool {
	return d.Status.ObservedGeneration == d.Generation && d.Status.AvailableReplicas >= *d.Spec.Replicas
}

// SetupWithManager sets up the controller with the Manager.
func (r *GuestBookReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		// Our own status updates do not change the generation, so skip them.
		For(&webappv1.GuestBook{}, builder.WithPredicates(predicate.GenerationChangedPredicate{})).
		Owns(&appsv1.Deployment{}).
		Owns(&corev1.Service{}).
		Complete(r)
}
