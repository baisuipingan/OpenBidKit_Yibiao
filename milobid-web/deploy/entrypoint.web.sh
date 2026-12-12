#!/bin/sh
set -eu

read_secret() {
    secret_path="/run/secrets/$1"
    secret_value=$(cat "$secret_path")
    if [ -z "$secret_value" ]; then
        printf 'Required secret is empty: %s\n' "$1" >&2
        return 1
    fi
    printf '%s' "$secret_value"
}

service_kind=$1
shift
case "$service_kind" in
    api)
        db_password=$(read_secret postgres_password)
        case "$db_password" in
            *[!0-9a-fA-F]*)
                printf '%s\n' 'postgres_password must be hexadecimal' >&2
                exit 65
                ;;
        esac
        export DATABASE_URL="postgres://milobid:${db_password}@db:5432/milobid?sslmode=disable"
        JWT_SECRET=$(read_secret jwt_secret)
        SECRETS_KEY=$(read_secret secrets_key)
        BOOTSTRAP_ADMIN_PASSWORD=$(read_secret bootstrap_admin_password)
        export JWT_SECRET SECRETS_KEY BOOTSTRAP_ADMIN_PASSWORD
        mkdir -p "$STORAGE_ROOT/templates/sample-assets"
        cp /opt/milobid/sample-assets/*.webp "$STORAGE_ROOT/templates/sample-assets/"
        if [ ! -f "$STORAGE_ROOT/templates/blank.docx" ]; then
            python3 /opt/milobid/make-blank-template.py \
                --output "$STORAGE_ROOT/templates/blank.docx" --target technical-plan
        fi
        ;;
    sidecar)
        ;;
    *)
        exit 64
        ;;
esac

AGENT_INTERNAL_TOKEN=$(read_secret agent_internal_token)
export AGENT_INTERNAL_TOKEN
exec "$@"
