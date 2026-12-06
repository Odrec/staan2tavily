#!/bin/sh
# Creates .env for the test setup: random LibreChat secrets and mapper key,
# plus STAAN_API_KEY and LLM_API_KEY taken from the repository's .env.
set -eu
cd "$(dirname "$0")"
if [ -e .env ]; then
	echo ".env exists, not overwriting" >&2
	exit 1
fi
umask 077
{
	echo "CREDS_KEY=$(openssl rand -hex 32)"
	echo "CREDS_IV=$(openssl rand -hex 16)"
	echo "JWT_SECRET=$(openssl rand -hex 32)"
	echo "JWT_REFRESH_SECRET=$(openssl rand -hex 32)"
	echo "MAPPER_KEY=$(openssl rand -hex 24)"
	grep -E '^(STAAN_API_KEY|LLM_API_KEY)=' ../../.env
	echo "# Test matrix"
	echo "EXTRACT_CONTENT_MODE=relevant"
	echo "SEARCH_CHUNK_SIZE=150"
} > .env
echo "wrote $(pwd)/.env"
