#!/usr/bin/env bash
# Runs the e2e tests against an OpenWrt router booted from the official
# rootfs image in a local container.
set -euo pipefail

version=${OPENWRT_VERSION:-25.12.6}

# The arm images are published under OpenWrt's own architecture name, which
# container runtimes do not match to arm64 on their own.
case "$(uname -m)" in
	arm64 | aarch64) target=armsr-armv8 platform=linux/aarch64_generic ;;
	*) target=x86-64 platform=linux/amd64 ;;
esac

image=${OPENWRT_IMAGE:-docker.io/openwrt/rootfs:${target}-${version}}
name=external-dns-openwrt-e2e
username=external-dns
password=e2e-password

cleanup() { docker rm --force "$name" >/dev/null 2>&1 || true; }
trap cleanup EXIT
cleanup

retry() {
	for _ in $(seq 60); do
		if "$@" >/dev/null 2>&1; then
			return 0
		fi
		sleep 1
	done
	echo "timed out: $*" >&2
	return 1
}

docker run --detach --name "$name" --platform "$platform" --privileged --publish 127.0.0.1::80 "$image" /sbin/init >/dev/null

# Reconfiguring the network fails until procd is up and first boot has written the defaults.
retry docker exec "$name" sh -c 'ubus call service list && uci get network.lan'

inspect() { docker inspect --format "{{range .NetworkSettings.Networks}}{{.$1}}{{end}}" "$name"; }

# netifd takes over eth0 with the image's default LAN address, so the published
# port is dead until the LAN is given the address the container runtime assigned.
docker exec --interactive "$name" sh -s >/dev/null <<SETUP
set -e
uci set network.lan.ipaddr='$(inspect IPAddress)/$(inspect IPPrefixLen)'
uci set network.lan.gateway='$(inspect Gateway)'
uci commit network
/etc/init.d/firewall stop
/etc/init.d/network restart
cat > /usr/share/rpcd/acl.d/external-dns.json <<'ACL'
$(cat "$(dirname "$0")/rpcd-acl.json")
ACL
uci add rpcd login
uci set rpcd.@login[-1].username='$username'
uci set rpcd.@login[-1].password="\$(uhttpd -m '$password')"
uci add_list rpcd.@login[-1].read='external-dns'
uci add_list rpcd.@login[-1].write='external-dns'
uci commit rpcd
/etc/init.d/rpcd restart
SETUP

url="http://$(docker port "$name" 80/tcp | head -n 1)"

login() {
	curl --silent --fail --max-time 5 "$url/ubus" --header 'Content-Type: application/json' \
		--data '{"jsonrpc":"2.0","id":1,"method":"call","params":["00000000000000000000000000000000","session","login",{"username":"'"$username"'","password":"'"$password"'"}]}' |
		grep --quiet ubus_rpc_session
}
retry login

OPENWRT_E2E_URL=$url \
	OPENWRT_E2E_USERNAME=$username \
	OPENWRT_E2E_PASSWORD=$password \
	OPENWRT_E2E_CONTAINER=$name \
	go test -tags e2e -count 1 -v ./e2e/...
