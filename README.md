# goOperator

A small Kubernetes operator written in Go with [Kubebuilder](https://book.kubebuilder.io/). I use it to learn how controllers work, so it is not meant for production.

It adds a `GuestBook` resource. For each one, the operator runs the Kubernetes guestbook sample app: a PHP frontend and a Redis instance.

```yaml
apiVersion: webapp.attgua.dev/v1
kind: GuestBook
metadata:
  name: guestbook-sample
spec:
  redisName: redis-sample   # optional, immutable
  frontend:
    replicas: 2             # default 1
    servingPort: 8080       # default 8080
```

## How it works

On every change to a `GuestBook`, or to an object it owns, the controller:

1. creates or corrects a Deployment and a Service for Redis and for the frontend;
2. updates the status with the URL and a `Ready` condition.

Some choices worth knowing:

- **Deletion:** children have an owner reference, so Kubernetes removes them together with the `GuestBook`.
- **Drift:** manual changes to managed fields are reverted.
- **Ownership:** the operator never takes over an existing Deployment or Service that it did not create. It reports the problem in the `Ready` condition instead.
- **Permissions:** the ClusterRole has no wildcards and no delete permission.

## Try it

You need Go, Docker, `kubectl` and a test cluster such as [kind](https://kind.sigs.k8s.io/).

```sh
kind create cluster
make install   # install the CRD
make run       # run the controller on your machine
```

In another terminal:

```sh
kubectl apply -f config/samples/webapp_v1_guestbook.yaml
kubectl get guestbooks
```

## Tests

```sh
make test
```

The tests run against a real API server through [envtest](https://book.kubebuilder.io/reference/envtest.html), so no cluster is needed.

## Limits

Redis runs as a single replica without persistence, so its data is lost when the Pod restarts.
