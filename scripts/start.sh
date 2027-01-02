#!/usr/bin/env bash
# Starts Forge. The first run asks for the logins (Enter takes the default) and creates the bots.
# ./scripts/start.sh --reset deletes all data and sets up again.
set -euo pipefail
cd "$(dirname "$0")/.."

API=http://localhost:8080/api

die() { echo "Error: $*" >&2; exit 1; }
secret() { head -c 24 /dev/urandom | od -An -tx1 | tr -d ' \n'; }

env_get() { { grep "^$1=" .env || true; } | tail -1 | cut -d= -f2- | sed "s/^'\(.*\)'\$/\1/"; }

set_env() {
  grep -v "^$1=" .env > .env.tmp || true
  printf '%s=%s\n' "$1" "$2" >> .env.tmp
  mv .env.tmp .env
  chmod 600 .env
}

# ask VARIABLE "question" default
ask() {
  local value
  read -rp "$2 [$3]: " value
  printf -v "$1" '%s' "${value:-$3}"
}

# ask_password VARIABLE "question" default
ask_password() {
  local value again
  read -rsp "$2 [Enter for default]: " value; echo
  if [ -n "$value" ]; then
    read -rsp "Repeat it: " again; echo
    [ "$value" = "$again" ] || die "the passwords do not match"
  fi
  printf -v "$1" '%s' "${value:-$3}"
}

# Database and queue logins go into connection addresses, so only safe characters are allowed.
check_name() { [[ "$1" =~ ^[a-z_][a-z0-9_]*$ ]] || die "a username takes a-z, 0-9 and _ only"; }
check_secret() { [[ "$1" =~ ^[A-Za-z0-9_.-]+$ ]] || die "this password takes letters, digits, _ . - only"; }

sign_in() {
  token=""
  for _ in 1 2 3 4 5; do
    token=$(E="$1" P="$2" jq -n '{email: env.E, password: env.P}' |
      curl -s -H 'Content-Type: application/json' -d @- "$API/auth/login" |
      jq -r '.accessToken // empty') || true
    [ -n "$token" ] && return 0
    sleep 3
  done
  return 1
}

case "${1:-}" in "") reset=no ;; --reset) reset=yes ;; *) die "usage: $0 [--reset]" ;; esac

for tool in docker curl jq; do
  command -v "$tool" >/dev/null || die "$tool is not installed"
done
docker info >/dev/null 2>&1 || die "Docker is not running, or you may not use it"

had_env=yes; [ -f .env ] || { cp .env.example .env; had_env=no; }

project=$(docker compose config --format json | jq -r .name)
volumes=$(docker volume ls -q --filter "label=com.docker.compose.project=$project")
if [ "$had_env$reset" = nono ] && [ -n "$volumes" ]; then rm .env; die "data exists but .env is missing: restore your old .env, or run with --reset"; fi

if [ -z "$volumes" ] || [ "$reset" = yes ]; then
  if [ -n "$volumes" ]; then
    read -rp "This deletes ALL Forge data. Type delete to go on: " answer
    [ "$answer" = delete ] || die "nothing was changed"
  fi

  ask email "Admin email" admin@forge.local
  email=$(printf '%s' "$email" | tr '[:upper:]' '[:lower:]')
  [[ "$email" =~ ^[^[:space:]@\']+@[^[:space:]@\']+\.[^[:space:]@\']+$ ]] || die "that is not an email address"
  ask_password password "Admin password, 8 to 72 characters" admin12345
  [ "${#password}" -ge 8 ] && [ "${#password}" -le 72 ] || die "the admin password must be 8 to 72 characters"
  [[ "$password" != *\'* ]] || die "the admin password cannot contain a single quote"

  ask db_user "Database username" forge
  check_name "$db_user"
  ask_password db_password "Database password" forge
  check_secret "$db_password"
  ask mq_user "RabbitMQ username" forge
  check_name "$mq_user"
  [ "$mq_user" != guest ] || die "RabbitMQ only lets guest connect from its own machine"
  ask_password mq_password "RabbitMQ password" forge
  check_secret "$mq_password"

  # Delete only now, when all the input has been accepted.
  [ -z "$volumes" ] || docker compose down -v
  find services -name keys-cache.json -delete

  set_env BOOTSTRAP_ADMIN_EMAIL "$email"
  set_env BOOTSTRAP_ADMIN_PASSWORD "'$password'"
  set_env DB_USER "$db_user"
  set_env DB_PASSWORD "$db_password"
  set_env RABBIT_USER "$mq_user"
  set_env RABBIT_PASSWORD "$mq_password"
  set_env GATEWAY_SECRET "$(secret)"
  set_env SIGNING_KEY_SECRET "$(secret)"
  case "$(env_get GITHUB_WEBHOOK_SECRET)" in
    "" | dev-webhook-secret) set_env GITHUB_WEBHOOK_SECRET "$(secret)" ;;
  esac
  # Bot tokens from an earlier database no longer work.
  for key in TRIAGE_BOT_TOKEN TRIAGE_BOT_ID STANDUP_BOT_TOKEN NUDGE_BOT_TOKEN GITHUB_BOT_TOKEN; do
    set_env "$key" ""
  done
fi

echo "Building and starting. The first time takes several minutes."
docker compose up -d --build --wait

missing=()
for name in TRIAGE STANDUP NUDGE GITHUB; do
  [ -n "$(env_get "${name}_BOT_TOKEN")" ] || missing+=("$name")
done

if [ "${#missing[@]}" -gt 0 ]; then
  email=$(env_get BOOTSTRAP_ADMIN_EMAIL)
  password=$(env_get BOOTSTRAP_ADMIN_PASSWORD)
  if ! sign_in "${email:-admin@forge.local}" "${password:-admin12345}"; then
    echo "The admin login in .env did not work. Enter the current one."
    read -rp "Admin email: " email
    read -rsp "Admin password: " password; echo
    sign_in "$email" "$password" || die "could not sign in. Try: docker compose logs identity gateway"
  fi

  for name in "${missing[@]}"; do
    reply=$(jq -n --arg n "$name bot" '{name: $n, scopes: ["tasks:read", "tasks:write"], expiresInDays: 90}' |
      curl -s -H "Authorization: Bearer $token" -H 'Content-Type: application/json' -d @- "$API/bots")
    bot_token=$(printf '%s' "$reply" | jq -r '.token // empty')
    [ -n "$bot_token" ] || die "could not create the $name bot: $reply"
    set_env "${name}_BOT_TOKEN" "$bot_token"
    if [ "$name" = TRIAGE ]; then
      set_env TRIAGE_BOT_ID "$(printf '%s' "$reply" | jq -r .member.id)"
    fi
  done
  # Restart the services that read the bot settings.
  docker compose up -d --wait
fi

echo
echo "Forge is running at http://localhost:5173 (emails appear at http://localhost:8025)."
