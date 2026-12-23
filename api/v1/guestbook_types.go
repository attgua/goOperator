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

package v1

import (
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// GuestBookSpec defines the desired state of GuestBook.
// +kubebuilder:validation:XValidation:rule="has(self.redisName) == has(oldSelf.redisName) && (!has(self.redisName) || self.redisName == oldSelf.redisName)",message="redisName is immutable"
type GuestBookSpec struct {
	// +optional
	// +kubebuilder:default={}
	FrontEnd FrontendSpec `json:"frontend,omitempty"`

	// RedisName is the name of the Redis Deployment and Service.
	// Defaults to "<guestbook name>-redis".
	// +optional
	// +kubebuilder:validation:MaxLength=63
	// +kubebuilder:validation:Pattern=`^[a-z]([-a-z0-9]*[a-z0-9])?$`
	RedisName string `json:"redisName,omitempty"`
}

// FrontendSpec defines the desired state of the web frontend.
type FrontendSpec struct {
	// +optional
	Resources corev1.ResourceRequirements `json:"resources,omitempty"`

	// ServingPort is the port exposed by the frontend Service.
	// +optional
	// +kubebuilder:default=8080
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=65535
	ServingPort int32 `json:"servingPort,omitempty"`

	// +optional
	// +kubebuilder:default=1
	// +kubebuilder:validation:Minimum=0
	Replicas *int32 `json:"replicas,omitempty"`
}

// ConditionReady is true when both Redis and the frontend are available.
const ConditionReady = "Ready"

// GuestBookStatus defines the observed state of GuestBook.
type GuestBookStatus struct {
	// URL is the in-cluster address of the frontend.
	// +optional
	URL string `json:"url,omitempty"`

	// +optional
	// +listType=map
	// +listMapKey=type
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

//+kubebuilder:object:root=true
//+kubebuilder:subresource:status
//+kubebuilder:printcolumn:name="Ready",type=string,JSONPath=`.status.conditions[?(@.type=="Ready")].status`
//+kubebuilder:printcolumn:name="URL",type=string,JSONPath=`.status.url`

// GuestBook is the Schema for the guestbooks API
type GuestBook struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   GuestBookSpec   `json:"spec,omitempty"`
	Status GuestBookStatus `json:"status,omitempty"`
}

//+kubebuilder:object:root=true

// GuestBookList contains a list of GuestBook
type GuestBookList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []GuestBook `json:"items"`
}

func init() {
	SchemeBuilder.Register(&GuestBook{}, &GuestBookList{})
}
