#!/usr/bin/env bash
# Compares TCP and rudp across an impaired link between two network namespaces.
# It needs root, and the netem queueing discipline:
#
#	go build -o /tmp/netcompare ./cmd/netcompare
#	sudo rudp/netem.sh /tmp/netcompare
set -euo pipefail

program=$(realpath "$1")
size=${SIZE:-4} # MiB
a=rudp-a-$$ b=rudp-b-$$
server=

cleanup() {
	[ -z "$server" ] || kill "$server" 2>/dev/null || true
	ip netns del "$a" 2>/dev/null || true
	ip netns del "$b" 2>/dev/null || true
}
trap cleanup EXIT

modprobe sch_netem || true
modprobe tcp_bbr 2>/dev/null || true

ip netns add "$a"
ip netns add "$b"
ip link add rudp0 netns "$a" type veth peer name rudp1 netns "$b"
ip -n "$a" addr add 10.77.0.1/24 dev rudp0
ip -n "$b" addr add 10.77.0.2/24 dev rudp1
ip -n "$a" link set rudp0 up
ip -n "$b" link set rudp1 up
# Without this the kernel hands netem packets far larger than the wire's.
ip netns exec "$a" ethtool -K rudp0 tso off gso off gro off >/dev/null
ip netns exec "$b" ethtool -K rudp1 tso off gso off gro off >/dev/null

ip netns exec "$b" "$program" -serve 10.77.0.2:9000 &
server=$!
sleep 1

for loss in 0 0.1 1 2 5; do
	# 10 Mbit/s towards the receiver, 20 ms each way, the same loss both ways.
	# netem's limit counts the packets in flight as well as those queued.
	ip netns exec "$a" tc qdisc replace dev rudp0 root netem rate 10mbit delay 20ms loss "$loss%" limit 120
	ip netns exec "$b" tc qdisc replace dev rudp1 root netem delay 20ms loss "$loss%" limit 1000
	echo "10 Mbit/s, 40 ms round trip, $loss% loss, $size MiB:"
	for control in reno cubic bbr; do
		if ip netns exec "$a" sysctl -qw "net.ipv4.tcp_congestion_control=$control" 2>/dev/null; then
			ip netns exec "$a" "$program" -to 10.77.0.2:9000 -size "$size" -protocols tcp -label "tcp $control"
		fi
	done
	ip netns exec "$a" "$program" -to 10.77.0.2:9000 -size "$size" -protocols reno,bbr
done
