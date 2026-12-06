#!/usr/bin/env bash
# Deploys Credits to an Ubuntu server: both binaries, systemd services, and
# Caddy for HTTPS. Run from the repo root:
#
#   deploy/deploy.sh <server-ip> <ssh-key> <domain>
#   deploy/deploy.sh 140.238.1.2 ~/Downloads/oracle.key creditspay.duckdns.org
#
# Secrets go over SSH from .env and .env.local and never into git.
set -euo pipefail
ip=$1 key=$2 domain=$3
ssh_=(ssh -i "$key" -o StrictHostKeyChecking=accept-new "ubuntu@$ip")

if [[ $domain == *.duckdns.org ]]; then
  token=$(grep -E '^DUCKDNS_TOKEN=' .env | cut -d= -f2- | tr -d '[:space:]"')
  [[ -n $token ]] || { echo "DUCKDNS_TOKEN is missing in .env" >&2; exit 1; }
  r=$(curl -s "https://www.duckdns.org/update?domains=${domain%.duckdns.org}&token=$token&ip=$ip")
  [[ $r == OK ]] || { echo "DuckDNS update failed: $r" >&2; exit 1; }
  echo "DNS: $domain -> $ip"
fi

arch=$("${ssh_[@]}" uname -m)
[[ $arch == aarch64 ]] && goarch=arm64 || goarch=amd64
out=$(mktemp -d)
GOOS=linux GOARCH=$goarch CGO_ENABLED=0 go build -o "$out/credits" ./cmd/credits
GOOS=linux GOARCH=$goarch CGO_ENABLED=0 go build -o "$out/sources" ./cmd/sources
cp sources.json .env .env.local deploy/*.service "$out/"
mkdir -p "$out/data" && [[ -f data/ledger.jsonl ]] && cp data/ledger.jsonl "$out/data/"
# The latest scan, compressed: about 90 MB of JSON becomes a few MB.
[[ -f data/scores.json ]] && gzip -c data/scores.json > "$out/data/scores.json.gz"
[[ -f data/scores.json.proof ]] && cp data/scores.json.proof "$out/data/"
[[ -f data/refuel.jsonl ]] && cp data/refuel.jsonl "$out/data/"
# The ERC-8004 registry sample and its fingerprint.
[[ -f data/agents-scan.json ]] && gzip -c data/agents-scan.json > "$out/data/agents-scan.json.gz"
[[ -f data/agents-scan.json.proof ]] && cp data/agents-scan.json.proof "$out/data/"
echo "PUBLIC_URL=https://$domain" > "$out/public.env"
sed "s/{DOMAIN}/$domain/" deploy/Caddyfile > "$out/Caddyfile"

"${ssh_[@]}" 'sudo mkdir -p /opt/credits/data && sudo chown -R ubuntu /opt/credits && rm -rf /tmp/credits-up && mkdir /tmp/credits-up'
scp -q -i "$key" -r "$out"/. "ubuntu@$ip:/tmp/credits-up/"
rm -rf "$out"

"${ssh_[@]}" 'bash -s' <<'REMOTE'
set -euo pipefail
cd /tmp/credits-up
sudo systemctl stop credits credits-sources 2>/dev/null || true
cp credits sources sources.json .env .env.local public.env /opt/credits/
chmod 600 /opt/credits/.env /opt/credits/.env.local
[[ -f /opt/credits/data/ledger.jsonl ]] || cp -n data/ledger.jsonl /opt/credits/data/ 2>/dev/null || true
if [[ -f data/scores.json.gz ]]; then
  gunzip -c data/scores.json.gz > /opt/credits/data/scores.json.tmp && mv /opt/credits/data/scores.json.tmp /opt/credits/data/scores.json
  cp data/scores.json.proof /opt/credits/data/ 2>/dev/null || true
fi
[[ -f data/refuel.jsonl ]] && cat data/refuel.jsonl >> /opt/credits/data/refuel.jsonl && sort -u -o /opt/credits/data/refuel.jsonl /opt/credits/data/refuel.jsonl
if [[ -f data/agents-scan.json.gz ]]; then
  gunzip -c data/agents-scan.json.gz > /opt/credits/data/agents-scan.json.tmp && mv /opt/credits/data/agents-scan.json.tmp /opt/credits/data/agents-scan.json
  cp data/agents-scan.json.proof /opt/credits/data/ 2>/dev/null || true
fi
sudo cp credits.service credits-sources.service /etc/systemd/system/

if ! command -v caddy >/dev/null; then
  sudo apt-get update -qq && sudo apt-get install -y -qq caddy
fi
sudo cp Caddyfile /etc/caddy/Caddyfile

# Oracle's Ubuntu images reject inbound traffic in iptables besides SSH.
for p in 80 443; do
  sudo iptables -C INPUT -p tcp --dport $p -j ACCEPT 2>/dev/null || sudo iptables -I INPUT 5 -p tcp --dport $p -j ACCEPT
done
sudo sh -c 'command -v netfilter-persistent >/dev/null && netfilter-persistent save' >/dev/null 2>&1 || true

sudo systemctl daemon-reload
sudo systemctl enable --now credits-sources credits >/dev/null 2>&1
sudo systemctl restart credits-sources credits caddy
rm -rf /tmp/credits-up
REMOTE

echo "Deployed. Checking https://$domain ..."
for _ in $(seq 1 30); do
  curl -sf -m 10 "https://$domain/api/health" >/dev/null && { echo "Live: https://$domain"; exit 0; }
  sleep 5
done
echo "Not answering yet. Logs: ssh -i $key ubuntu@$ip 'journalctl -u credits -u credits-sources -u caddy -n 50'" >&2
exit 1
