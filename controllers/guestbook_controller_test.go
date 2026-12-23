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

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	webappv1 "kubecon/api/v1"
)

var _ = Describe("GuestBook controller", func() {
	var (
		ctx       context.Context
		namespace string
		guestbook *webappv1.GuestBook
	)

	reconcile := func() error {
		r := &GuestBookReconciler{Client: k8sClient, Scheme: scheme.Scheme}
		_, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(guestbook)})
		return err
	}
	get := func(name string, obj client.Object) {
		GinkgoHelper()
		Expect(k8sClient.Get(ctx, types.NamespacedName{Namespace: namespace, Name: name}, obj)).To(Succeed())
	}
	readyCondition := func() *metav1.Condition {
		GinkgoHelper()
		get(guestbook.Name, guestbook)
		condition := meta.FindStatusCondition(guestbook.Status.Conditions, webappv1.ConditionReady)
		Expect(condition).NotTo(BeNil())
		return condition
	}
	// envtest runs no Deployment controller, so tests set the status themselves.
	markAvailable := func(name string) {
		GinkgoHelper()
		var d appsv1.Deployment
		get(name, &d)
		d.Status.ObservedGeneration = d.Generation
		d.Status.Replicas = *d.Spec.Replicas
		d.Status.ReadyReplicas = *d.Spec.Replicas
		d.Status.AvailableReplicas = *d.Spec.Replicas
		Expect(k8sClient.Status().Update(ctx, &d)).To(Succeed())
	}

	BeforeEach(func() {
		ctx = context.Background()
		ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{GenerateName: "guestbook-"}}
		Expect(k8sClient.Create(ctx, ns)).To(Succeed())
		namespace = ns.Name
		guestbook = &webappv1.GuestBook{ObjectMeta: metav1.ObjectMeta{Name: "demo", Namespace: namespace}}
	})

	It("creates Redis and the frontend, owned by the GuestBook", func() {
		Expect(k8sClient.Create(ctx, guestbook)).To(Succeed())
		Expect(reconcile()).To(Succeed())

		for _, name := range []string{"demo-redis", "demo-frontend"} {
			var d appsv1.Deployment
			get(name, &d)
			Expect(metav1.IsControlledBy(&d, guestbook)).To(BeTrue())
			Expect(*d.Spec.Replicas).To(Equal(int32(1)))

			var s corev1.Service
			get(name, &s)
			Expect(metav1.IsControlledBy(&s, guestbook)).To(BeTrue())
			Expect(s.Spec.Selector).To(Equal(d.Spec.Template.Labels))
		}

		var frontend corev1.Service
		get("demo-frontend", &frontend)
		Expect(frontend.Spec.Ports[0].Port).To(Equal(int32(8080)))
		Expect(frontend.Spec.Ports[0].TargetPort.IntVal).To(Equal(int32(frontendPort)))
	})

	It("becomes Ready only when both Deployments are available", func() {
		Expect(k8sClient.Create(ctx, guestbook)).To(Succeed())
		Expect(reconcile()).To(Succeed())
		Expect(readyCondition().Status).To(Equal(metav1.ConditionFalse))

		markAvailable("demo-redis")
		Expect(reconcile()).To(Succeed())
		Expect(readyCondition().Status).To(Equal(metav1.ConditionFalse))

		markAvailable("demo-frontend")
		Expect(reconcile()).To(Succeed())
		Expect(readyCondition().Status).To(Equal(metav1.ConditionTrue))
		Expect(guestbook.Status.URL).To(Equal("http://demo-frontend." + namespace + ".svc:8080"))
	})

	It("reverts manual changes and does nothing when there is no drift", func() {
		Expect(k8sClient.Create(ctx, guestbook)).To(Succeed())
		Expect(reconcile()).To(Succeed())

		var d appsv1.Deployment
		get("demo-frontend", &d)
		*d.Spec.Replicas = 5
		Expect(k8sClient.Update(ctx, &d)).To(Succeed())
		Expect(reconcile()).To(Succeed())
		get("demo-frontend", &d)
		Expect(*d.Spec.Replicas).To(Equal(int32(1)))

		version := d.ResourceVersion
		Expect(reconcile()).To(Succeed())
		get("demo-frontend", &d)
		Expect(d.ResourceVersion).To(Equal(version))
	})

	It("does not take over a Deployment it does not own", func() {
		labels := map[string]string{"app": "other"}
		existing := &appsv1.Deployment{
			ObjectMeta: metav1.ObjectMeta{Name: "shared-redis", Namespace: namespace},
			Spec: appsv1.DeploymentSpec{
				Selector: &metav1.LabelSelector{MatchLabels: labels},
				Template: corev1.PodTemplateSpec{
					ObjectMeta: metav1.ObjectMeta{Labels: labels},
					Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "other", Image: "other"}}},
				},
			},
		}
		Expect(k8sClient.Create(ctx, existing)).To(Succeed())
		guestbook.Spec.RedisName = "shared-redis"
		Expect(k8sClient.Create(ctx, guestbook)).To(Succeed())

		Expect(reconcile()).To(MatchError(ContainSubstring("not owned by GuestBook")))
		Expect(readyCondition().Reason).To(Equal("ReconcileFailed"))
		get("shared-redis", existing)
		Expect(existing.Spec.Template.Spec.Containers[0].Image).To(Equal("other"))
	})

	It("ignores a GuestBook that no longer exists", func() {
		Expect(reconcile()).To(Succeed())
	})

	It("rejects an invalid port and changes to redisName", func() {
		guestbook.Spec.FrontEnd.ServingPort = -1
		Expect(k8sClient.Create(ctx, guestbook)).To(MatchError(ContainSubstring("servingPort")))

		guestbook.Spec.FrontEnd.ServingPort = 8080
		Expect(k8sClient.Create(ctx, guestbook)).To(Succeed())
		guestbook.Spec.RedisName = "renamed"
		Expect(k8sClient.Update(ctx, guestbook)).To(MatchError(ContainSubstring("redisName is immutable")))
	})
})
