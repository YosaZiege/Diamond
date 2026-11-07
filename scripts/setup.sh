#!/usr/bin/env bash
# Diamond server bootstrap (DeepSeek backend).
# Usage: ./scripts/setup.sh [MAIN_MACHINE_IP]
set -euo pipefail

DIAMOND_PORT=7331
MAIN_IP="${1:-}"

echo "=== Diamond Setup (DeepSeek) ==="

# ---- Go ----
if ! command -v go &>/dev/null; then
  echo "[1/4] Installing Go 1.22..."
  curl -fsSL https://go.dev/dl/go1.22.4.linux-amd64.tar.gz | sudo tar -C /usr/local -xz
  echo 'export PATH=$PATH:/usr/local/go/bin' >> ~/.bashrc
  export PATH=$PATH:/usr/local/go/bin
else
  echo "[1/4] Go $(go version | awk '{print $3}') found"
fi

# ---- Build Diamond ----
echo "[2/4] Building Diamond server..."
sudo mkdir -p /opt/diamond /var/lib/diamond
go build -o /tmp/diamond .
sudo cp /tmp/diamond /opt/diamond/diamond
sudo chmod +x /opt/diamond/diamond

# Create system user if missing
id -u diamond &>/dev/null || sudo useradd -r -s /bin/false diamond
sudo chown -R diamond:diamond /opt/diamond /var/lib/diamond

# ---- Systemd ----
echo "[3/4] Installing systemd service..."
sudo cp systemd/diamond.service /etc/systemd/system/diamond.service
sudo systemctl daemon-reload
sudo systemctl enable diamond
sudo systemctl restart diamond
sudo systemctl status diamond --no-pager

# ---- Firewall ----
if [ -n "$MAIN_IP" ]; then
  echo ""
  echo "Configuring UFW for main machine: $MAIN_IP"
  sudo ufw allow from "$MAIN_IP" to any port $DIAMOND_PORT comment "Diamond server"
  # Block everything else on this port
  sudo ufw deny in "$DIAMOND_PORT"
  sudo ufw --force enable
  echo "UFW rules applied."
fi

echo ""
echo "=== Done ==="
echo "Diamond: http://$(hostname -I | awk '{print $1}'):$DIAMOND_PORT/api/health"
echo "Set DIAMOND_LLM_KEY (and optionally DIAMOND_LLM_URL / DIAMOND_MODEL) in the service file."
echo "Log:     journalctl -u diamond -f"
