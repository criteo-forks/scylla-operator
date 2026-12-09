#!/bin/bash
#
# This file is open source software, licensed to you under the terms
# of the Apache License, Version 2.0 (the "License").  See the NOTICE file
# distributed with this work for additional information regarding copyright
# ownership.  You may not use this file except in compliance with the License.
#
# You may obtain a copy of the License at
#
#   http://www.apache.org/licenses/LICENSE-2.0
#
# Unless required by applicable law or agreed to in writing,
# software distributed under the License is distributed on an
# "AS IS" BASIS, WITHOUT WARRANTIES OR CONDITIONS OF ANY
# KIND, either express or implied.  See the License for the
# specific language governing permissions and limitations
# under the License.

set -euo pipefail

. /etc/os-release

debian_packages=(
    ca-certificates
    git
    make
)

fedora_packages=(
    git-core
    golang-bin
    make

    # Unfortunately podman doesn't work very well with kubernetes. See
    # https://fedoramagazine.org/docker-and-fedora-32/ for how to get
    # docker to work on a current fedora.
    moby-engine
)

if [ "$ID" = "fedora" ]
then
    sudo dnf install -y "${fedora_packages[@]}"
fi

if [ "$ID" = "ubuntu" ] || [ "$ID" = "debian" ]
then
    # If someone has a non-system installation of go, just use that.
    if ! which go
    then
        sudo apt-get install golang
    fi

    # Similarly for docker
    if ! which docker
    then
        sudo apt-get install -y docker.io
    fi

    sudo apt-get install -y "${debian_packages[@]}"
fi

ENVTEST_K8S_VERSION=1.34.1
GOBIN_DIR=$(go env GOPATH)/bin

go install sigs.k8s.io/controller-tools/cmd/controller-gen@v0.19.0 sigs.k8s.io/kustomize/kustomize/v5@v5.8.1
go install sigs.k8s.io/controller-runtime/tools/setup-envtest@v0.0.0-20261123162629-60736fa48f19

# Integration tests run against kube-apiserver and etcd binaries published for
# envtest. KUBEBUILDER_ASSETS has to be a single directory, so copy them next
# to the other tools. 1.34.1 is the newest control plane setup-envtest offers.
assets=$("$GOBIN_DIR/setup-envtest" use "$ENVTEST_K8S_VERSION" --bin-dir "$GOBIN_DIR/envtest-k8s" -p path)
cp "$assets/kube-apiserver" "$assets/etcd" "$GOBIN_DIR"
