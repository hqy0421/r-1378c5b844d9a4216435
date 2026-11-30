# Installation

`version-checker` can be installed using either static manifests or Helm.

---

## Install Using Static Manifests

To install using static manifests, run:

```sh
kubectl apply -k ./deploy/yaml
```

## Install Using Helm
To install using Helm, add the Jetstack Helm repository and install the chart:

```sh
helm repo add jetstack https://charts.jetstack.io
"jetstack" has been added to your repositories

helm install version-checker jetstack/version-checker
```

Output:

```sh
NAME: version-checker
LAST DEPLOYED: Wed Jul 12 17:47:41 2023
NAMESPACE: default
STATUS: deployed
REVISION: 1
TEST SUITE: None
```

### Prometheus Operator Integration

The Helm chart supports creating a [Prometheus Operator](https://github.com/prometheus-operator/prometheus-operator) `ServiceMonitor` to expose version-checker's metrics.

## Options

By default, version-checker will only test containers where the pod has the annotation
`enable.version-checker.io/*my-container*`, where `*my-container*` is the `name`
of the container in the pod.

However, by passing the following flag,`-a, --test-all-containers` version-checker will test all containers within the cluster.

### Supported Annotations

`version-checker` supports the following annotations to enrich version checking on image tags:

- `pin-major.version-checker.io/my-container: 4`: will pin the major version to
    check to 4 (`v4.0.0`).

- `pin-minor.version-checker.io/my-container: 3`: will pin the minor version to
    check to 3 (`v0.3.0`).

- `pin-patch.version-checker.io/my-container: 23`: will pin the patch version to
    check to 23 (`v0.0.23`).

- `use-metadata.version-checker.io/my-container: "true"`: will allow to search
    for image tags which contain information after the first part of the semver
    string. For example, this can be pre-releases or build metadata
    (`v1.2.4-alpha.0`, `v1.2.3-debian-r3`).

- `use-sha.version-checker.io/my-container: "true"`: will check against the latest
    SHA tag available. Essentially, the latest image by date. This is silently
    set to true if no image tag, or "latest" image tag is set. Cannot be used with
    any other options.

- `match-regex.version-checker.io/my-container: ^v\d+\.\d+\.\d+-debian-`: is
    used for only comparing against image tags which match the regex set. For
    example, the above annotation will only check against image tags which have
    the form of something like `v1.3.4-debian-r30`.
    `use-metadata.version-checker.io` is not required when this is set. All
    other options, apart from URL overrides, are ignored when this is set.

- `override-url.version-checker.io/my-container: docker.io/bitnami/etcd`: is
    used to change the URL for where to lookup where the latest image version
    is. In this example, the current version of `my-container` will be compared
    against the image versions in the `docker.io/bitnami/etcd` registry.

- `resolve-sha-to-tags.version-checker.io/my-container`: is used to
    resolve images specified using sha256 in kubernetes manifests to valid semver
    tags. To enable this the annotation value must be set to "true".

### Namespace default rules

A platform team can define image comparison rules for an entire namespace by
placing the option annotations on the `Namespace` object with a `/defaults`
suffix instead of a container name. A namespace default applies to every
container that has not explicitly set the corresponding option itself; pods in
namespaces without any of these annotations keep their existing behaviour.

For example, the following namespace pins the major version for every
container it runs:

```yaml
apiVersion: v1
kind: Namespace
metadata:
  name: team-a
  annotations:
    pin-major.version-checker.io/defaults: "1"
```

All of the supported options accept the `/defaults` suffix:
`pin-major`, `pin-minor`, `pin-patch`, `use-metadata`, `use-sha`,
`match-regex`, `override-url` and `resolve-sha-to-tags`.

#### Allowing containers to tighten the rules

By default a container may only inherit the namespace defaults; it cannot widen
or replace them. A container that needs a stricter constraint is allowed to do
so only for the fields listed in the
`allow-tightening.version-checker.io` namespace annotation, which takes a
comma separated list of field names:

```yaml
apiVersion: v1
kind: Namespace
metadata:
  name: team-a
  annotations:
    pin-major.version-checker.io/defaults: "1"
    # Containers may add a deeper minor/patch pin on top of the namespace
    # major pin, but may not move to another major version.
    allow-tightening.version-checker.io: "pin-minor,pin-patch"
```

The recognised field names are: `pin-major`, `pin-minor`, `pin-patch`,
`match-regex`, `use-metadata`, `use-sha`, `resolve-sha-to-tags` and
`override-url`.

Tightening is strictly additive:

- A pin may only be extended deeper in the major/minor/patch hierarchy and
  existing pin values cannot be changed. Setting a patch pin still requires
  restating the matching major and minor pin annotations, but restating the
  exact namespace value needs no entry in `allow-tightening`.
- A namespace `match-regex` cannot be replaced by a different regex.
- `use-metadata` can only be turned off, never turned back on.
- `use-sha` cannot be combined with any semver option regardless of where each
  option originated.

An invalid combination (for example an override for a field that is not
allow-listed, or one that would widen the candidate set) is rejected together
with the annotation that introduced it. version-checker then keeps using the
last valid policy for that container instead of dropping the version check.
When a namespace policy changes, every monitored pod in that namespace
recomputes its effective options and re-runs its lookups; results cached under
the previous query policy are never reused.
