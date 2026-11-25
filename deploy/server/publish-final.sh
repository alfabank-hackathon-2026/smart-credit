#!/usr/bin/env bash
set -euo pipefail

install_docker=false
if [[ ${1:-} == --install-docker ]]; then
    install_docker=true
    shift
fi
if [[ $# != 2 || ! $1 =~ ^root@[a-zA-Z0-9.-]+$ || ! -r $2 ]]; then
    echo 'Usage: bash deploy/server/publish-final.sh [--install-docker] root@host /path/to/ssh-key' >&2
    exit 2
fi

deployer_dir=$(cd -- "$(dirname -- "$0")" && pwd)
repository=$(git -C "$deployer_dir" rev-parse --show-toplevel)
revision=$(git -C "$repository" rev-parse --verify HEAD)
target=$1
control_dir=$(mktemp -d /tmp/smart-credit-ssh.XXXXXXXXXX)
ssh_options=(-o StrictHostKeyChecking=ask -o IdentitiesOnly=yes -o ConnectTimeout=30
             -o ServerAliveInterval=20 -o ServerAliveCountMax=6 -o ControlMaster=auto
             -o ControlPersist=60 -o "ControlPath=$control_dir/control" -i "$2")
ssh_command=(ssh "${ssh_options[@]}" "$target")
stage=

cleanup() {
    if ssh "${ssh_options[@]}" -O check "$target" >/dev/null 2>&1; then
        if [[ -n $stage ]]; then
            "${ssh_command[@]}" "rm -rf -- '$stage'" || true
        fi
        ssh "${ssh_options[@]}" -O exit "$target" >/dev/null 2>&1 || true
    fi
    rm -rf -- "$control_dir"
}
trap cleanup EXIT

echo "Checking the server for Smart Credit ${revision:0:12}"
"${ssh_command[@]}" "bash -se -- '$install_docker'" <<'REMOTE'
set -u
test "$(id -u)" = 0
if ! command -v docker >/dev/null; then
    if [[ $1 != true ]]; then
        echo 'Docker is missing on the server. Rerun the publisher with --install-docker for Ubuntu or Debian.' >&2
        exit 1
    fi
    . /etc/os-release
    case ${ID:-} in
        ubuntu) codename=${UBUNTU_CODENAME:-${VERSION_CODENAME:-}} ;;
        debian) codename=${VERSION_CODENAME:-} ;;
        *) echo "Automatic Docker installation does not support ${PRETTY_NAME:-this Linux distribution}." >&2; exit 1 ;;
    esac
    if [[ ! $codename =~ ^[a-z0-9-]+$ ]]; then
        echo "Could not determine the release codename for $ID." >&2
        exit 1
    fi

    echo "Installing Docker Engine, Compose and Buildx on ${PRETTY_NAME:-$ID}"
    export DEBIAN_FRONTEND=noninteractive
    apt-get update
    apt-get install -y --no-remove --no-install-recommends ca-certificates curl git openssl python3
    if [[ ! -e /etc/apt/sources.list.d/docker.sources && ! -e /etc/apt/sources.list.d/docker.list ]]; then
        install -d -m 0755 /etc/apt/keyrings
        docker_key=$(mktemp)
        trap 'rm -f -- "$docker_key"' EXIT
        curl -fsSL --retry 3 "https://download.docker.com/linux/$ID/gpg" -o "$docker_key"
        install -m 0644 "$docker_key" /etc/apt/keyrings/docker.asc
        cat > /etc/apt/sources.list.d/docker.sources <<APT_SOURCE
Types: deb
URIs: https://download.docker.com/linux/$ID
Suites: $codename
Components: stable
Architectures: $(dpkg --print-architecture)
Signed-By: /etc/apt/keyrings/docker.asc
APT_SOURCE
        apt-get update
    fi
    apt-get install -y --no-remove --no-install-recommends docker-ce docker-ce-cli containerd.io docker-buildx-plugin docker-compose-plugin
    systemctl enable --now docker
fi
for command in git openssl python3 flock; do
    command -v "$command" >/dev/null || { echo "Missing server command: $command" >&2; exit 1; }
done
docker info --format 'Docker Engine {{.ServerVersion}}'
docker compose version
docker buildx version
python3 -c 'import tarfile; assert hasattr(tarfile, "data_filter"), "Update Python to a version with tarfile.data_filter"'
printf 'CPU cores: '; nproc
awk '/^MemTotal:/ {printf "RAM: %.1f GiB\n", $2 / 1024 / 1024}' /proc/meminfo
df -h /opt
REMOTE

remote_stage=$("${ssh_command[@]}" 'umask 077 && mktemp -d /tmp/smart-credit-final.XXXXXXXXXX')
[[ $remote_stage =~ ^/tmp/smart-credit-final\.[a-zA-Z0-9]+$ ]] || { echo 'Unexpected staging directory' >&2; exit 1; }
stage=$remote_stage

echo "Uploading Smart Credit ${revision:0:12}"
COPYFILE_DISABLE=1 tar --format ustar -C "$deployer_dir" -cf - deploy.py smoke.py compose.server.yml compose.final.yml edge.final.conf ops.Dockerfile |
    "${ssh_command[@]}" "tar -xf - -C '$stage'"
git -C "$repository" archive --format=tar "$revision" |
    "${ssh_command[@]}" "umask 077 && cat > '$stage/source.tar'"

"${ssh_command[@]}" "bash -se -- '$stage' '$revision'" <<'REMOTE'
umask 077
stage=$1
revision=$2
export DEPLOY_ROOT=/opt/smart-credit-final
install -d -m 0700 "$DEPLOY_ROOT" "$DEPLOY_ROOT/deployer"
exec 9>"$DEPLOY_ROOT/publish.lock"
flock -n 9 || { echo 'Another final deployment is running' >&2; exit 1; }
for file in deploy.py smoke.py compose.server.yml compose.final.yml edge.final.conf ops.Dockerfile; do
    install -m 0600 "$stage/$file" "$DEPLOY_ROOT/deployer/$file"
done
python3 "$DEPLOY_ROOT/deployer/deploy.py" --final --retry --archive "$stage/source.tar" --sha "$revision" </dev/null
"$DEPLOY_ROOT/compose" ps
REMOTE
