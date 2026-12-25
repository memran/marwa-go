#!/bin/sh
# Installs [[.Name]] on a Linux server, or updates it: running it again keeps all
# data and settings.
#
#   sudo sh install.sh                         asks what it needs to know
#   sudo sh install.sh --unattended [OPTIONS]  asks nothing
#
#   --domain NAME          host name; it gets an HTTPS certificate by itself.
#                          Without one, only this machine can open the pages
[[- if .SaaS]]
#   --admin-email EMAIL    first administrator
#   --smtp-host HOST       mail server; SMTP_USER, SMTP_PASSWORD and MAIL_FROM can
#                          be in .env. Without one, mails go to the log
[[- end]]
#   --backup-dir DIR       where backups go (/var/backups/[[.Name]]); "none" makes none
#   --analytics            also runs ClickHouse
#   --no-firewall          leaves the firewall alone
#   --no-start             only prepares everything
set -eu
cd "$(dirname "$0")"

say() { printf '\n== %s\n' "$*"; }
die() { echo "install: $*" >&2; exit 1; }

unattended=; firewall=1; start=1; analytics=; domain=; backup=[[if .SaaS]]; email=; smtp=[[end]]
while [ $# -gt 0 ]; do
  case $1 in
    --unattended) unattended=1;; --analytics) analytics=1;; --no-firewall) firewall=;; --no-start) start=;;
    --domain|[[if .SaaS]]--admin-email|--smtp-host|[[end]]--backup-dir)
      [ $# -ge 2 ] || die "$1 needs a value"
      case $1 in --domain) domain=$2;; [[if .SaaS]]--admin-email) email=$2;; --smtp-host) smtp=$2;; [[end]]--backup-dir) backup=$2;; esac
      shift;;
    -h|--help) sed -n '2,/^set -eu/{/^set/d;s/^# \{0,1\}//;p;}' "$0"; exit 0;;
    *) die "unknown option $1; see --help";;
  esac
  shift
done

# --- the server ---------------------------------------------------------------
[ "$(id -u)" = 0 ] || die "run it as root: sudo sh install.sh"
[ "$(uname -s)" = Linux ] || die "only Linux is supported"
case $(uname -m) in x86_64|aarch64) ;; *) die "$(uname -m) is not supported";; esac
. /etc/os-release
say "$PRETTY_NAME, $(nproc) CPUs, $(awk '/^MemTotal/{printf "%.0f", $2/1048576}' /proc/meminfo) GB of memory, $(df -Ph . | awk 'NR==2{print $4}') of disk space free"
[ "$(awk '/^MemTotal/{print int($2/1048576)}' /proc/meminfo)" -ge 1 ] || echo "Warning: less than 2 GB of memory; this will do for trying things out only."
[ "$(df -Pk . | awk 'NR==2{print int($4/1048576)}')" -ge 15 ] || echo "Warning: less than 15 GB of disk space."

packages() {
  if command -v apt-get >/dev/null; then apt-get update -qq && DEBIAN_FRONTEND=noninteractive apt-get install -y -qq "$@" >/dev/null
  else dnf install -y -q "$@"; fi
}
docker_repo() { # from Docker's own signed packages
  case " $ID ${ID_LIKE:-} " in
    *" ubuntu "*) dist=ubuntu; code=${UBUNTU_CODENAME:-$VERSION_CODENAME};;
    *" debian "*) dist=debian; code=${VERSION_CODENAME:-};;
    *" fedora "*|*" rhel "*|*" centos "*)
      dist=rhel; [ "$ID" = fedora ] && dist=fedora; [ "$ID" = centos ] && dist=centos
      curl -fsSL "https://download.docker.com/linux/$dist/docker-ce.repo" -o /etc/yum.repos.d/docker-ce.repo; return;;
    *) die "install Docker with the Compose plugin yourself on $PRETTY_NAME, then run this again";;
  esac
  install -d -m 755 /etc/apt/keyrings
  curl -fsSL "https://download.docker.com/linux/$dist/gpg" -o /etc/apt/keyrings/docker.asc
  echo "deb [arch=$(dpkg --print-architecture) signed-by=/etc/apt/keyrings/docker.asc] https://download.docker.com/linux/$dist $code stable" > /etc/apt/sources.list.d/docker.list
}
# Until every module can be downloaded, they have to come with this directory.
if grep -qE '^(replace )?.* => ([A-Za-z]:)?[./]' go.mod && [ ! -d deploy/vendor ]; then
  die "go.mod refers to a directory of the computer where this was written. Run there: go mod vendor -o deploy/vendor
         and copy the project again"
fi
missing=; for c in curl openssl; do command -v $c >/dev/null || missing="$missing $c"; done
[ -z "$missing" ] || packages ca-certificates $missing
if ! docker compose version >/dev/null 2>&1; then
  say "Installing Docker"
  docker_repo
  packages docker-ce docker-ce-cli containerd.io docker-buildx-plugin docker-compose-plugin
fi
if ! docker info >/dev/null 2>&1; then
  if [ -d /run/systemd/system ]; then systemctl enable --now docker || true; else service docker start || true; fi
  n=0; until docker info >/dev/null 2>&1; do n=$((n + 1)); [ $n -lt 30 ] || die "Docker does not start; see journalctl -u docker, or /var/log/docker.log"; sleep 1; done
fi
echo "Docker $(docker version -f '{{.Server.Version}}'), Compose $(docker compose version --short)"

# --- questions ----------------------------------------------------------------
get() { [ -f .env ] || return 0; sed -n "s/^$1=//p" .env | tail -1; }
put() { touch .env; { grep -v "^$1=" .env || true; echo "$1=$2"; } > .env.new; cat .env.new > .env; rm .env.new; }
ask() { # variable, question, default
  eval "now=\$$1"; [ -n "$now" ] || now=$3
  if [ -z "$unattended" ]; then printf '%s [%s]: ' "$2" "$now"; read -r a || a=; [ -z "$a" ] || now=$a; fi
  eval "$1=\$now"
}
umask 077
say "Settings (stored in $(pwd)/.env)"
site=$(get SITE_ADDRESS); [ "$site" = :80 ] && site=
ask domain "Host name, for HTTPS (empty: none)" "$site"
case "$domain" in *[!A-Za-z0-9.-]*) die "'$domain' is not a host name";; esac
ask backup "Directory for backups (none: no backups)" "$(get BACKUP_DIR | grep . || echo /var/backups/[[.Name]])"
case $backup in none|/*) ;; *) die "the directory for backups must start with /";; esac
[[- if .SaaS]]
ask email "Email address of the first administrator" "$(get ADMIN_EMAIL | grep . || echo admin@example.com)"
case $email in *@*) ;; *) die "'$email' is not an email address";; esac
ask smtp "Mail server (empty: mails go to the log)" "$(get SMTP_HOST)"
if [ -n "$smtp" ]; then
  user=; password=; from=
  ask user "User at the mail server" "$(get SMTP_USER)"
  if [ -z "$unattended" ]; then
    printf 'Password at the mail server [%s]: ' "$([ -z "$(get SMTP_PASSWORD)" ] || echo unchanged)"
    stty -echo 2>/dev/null || true; read -r password || password=; stty echo 2>/dev/null || true; echo
  fi
  ask from "Sender of mails" "$(get MAIL_FROM | grep . || echo "noreply@${domain:-localhost}")"
  put SMTP_HOST "$smtp"; put SMTP_USER "$user"; put MAIL_FROM "$from"; put MAIL_LOG false
  # In single quotes, Compose takes every character as it is.
  case $password in '') ;; *"'"*) die "the installer cannot store a password with a single quote; put it into .env yourself";; *) put SMTP_PASSWORD "'$password'";; esac
fi
put ADMIN_EMAIL "$email"
[[- end]]

# --- settings and storage -----------------------------------------------------
put BACKUP_DIR "$backup"
sh deploy/gen-env.sh >/dev/null
chmod 600 .env
profiles=
if [ "$backup" != none ]; then
  profiles=backup
  put BACKUP_POSTGRESQL "$backup/postgresql"; put BACKUP_CLICKHOUSE "$backup/clickhouse"
  # The users of PostgreSQL and ClickHouse in their images.
  install -d -m 711 "$backup"; install -d -m 700 -o 999 -g 999 "$backup/postgresql"; install -d -m 700 -o 101 -g 101 "$backup/clickhouse"
fi
case ",$(get COMPOSE_PROFILES)," in *,analytics,*) analytics=1;; esac
if [ -n "$analytics" ]; then profiles="$profiles,analytics"; put BACKUP_ANALYTICS true; fi
put COMPOSE_PROFILES "${profiles#,}"
if [ -n "$domain" ]; then put SITE_ADDRESS "$domain"; put APP_URL "https://$domain"; put WEB_HTTP 80; put WEB_HTTPS 443; fi
# Containers read these as other users.
chmod 755 . deploy deploy/config deploy/certs; chmod a+r deploy/config/*

# --- network ------------------------------------------------------------------
# All ports of docker-compose.yml that are not for this machine only, as 443/tcp.
public=$(docker compose config | awk '$1=="-"{ip=""} {k=$1; if (k=="-") k=$2} k=="host_ip:"{ip=$NF} k=="published:"{gsub(/"/,"",$NF); port=$NF} k=="protocol:"&&port!=""{if (ip!~/^"?127\./) print port "/" $NF; port=""}' | sort -u)
[ -n "$(docker compose ps -q 2>/dev/null)" ] || for p in $public; do
  case $p in */udp) kind=-Hlun;; *) kind=-Hltn;; esac
  ! ss $kind "sport = :${p%/*}" 2>/dev/null | grep -q . || die "port $p is in use by another program"
done
if [ -n "$firewall" ] && [ -n "$public" ]; then
  if command -v ufw >/dev/null && ufw status | grep -q '^Status: active'; then for p in $public; do ufw allow "$p" >/dev/null; done; echo "ufw: opened" $public
  elif command -v firewall-cmd >/dev/null && firewall-cmd --state >/dev/null 2>&1; then for p in $public; do firewall-cmd -q --permanent --add-port="$p"; done; firewall-cmd -q --reload; echo "firewalld: opened" $public; fi
fi

# --- start --------------------------------------------------------------------
say "Building"
docker compose build -q
[ -n "$start" ] || { echo "Ready. Start it with: docker compose up -d"; exit 0; }
say "Starting"
docker compose up -d --quiet-pull --remove-orphans
n=0; until ! docker compose ps --format '{{.Health}}' | grep -qE 'starting|unhealthy'; do
  n=$((n + 1)); [ $n -lt 150 ] || { docker compose ps; die "some services are not healthy; see docker compose logs"; }; sleep 2
done
docker compose ps --format '{{.Service}}: {{.Status}}'

say "Ready"
if [ -n "$domain" ]; then echo "Address    https://$domain"
else echo "Address    http://localhost:8070, on this machine only (see --domain)"; fi
[[- if .SaaS]]
echo "Sign in    $(get ADMIN_EMAIL) with ADMIN_PASSWORD from .env. Then change the password and turn on two-step login"
[ -n "$(get SMTP_HOST)" ] || echo "Mails      go to the log: docker compose logs worker"
[[- end]]
[ "$backup" = none ] || echo "Backups    $backup; copy it to another place regularly"
echo "Keep a copy of $(pwd)/.env in a safe place: without SECRETS_KEY, stored secrets are lost."
