# Builds the Hasura metadata apply job. It extends the official Hasura CLI
# image with the version-controlled metadata project (deploy/hasura/project)
# and a small entrypoint that renders the API base URL placeholder before
# running `hasura metadata apply`.
#
# Usage:
#   docker build -t nusantara-finance-hasura-metadata:local \
#     --build-arg HASURA_VERSION=v2.51.11 deploy/hasura
ARG HASURA_VERSION=v2.51.11
FROM hasura/graphql-engine:${HASURA_VERSION}.cli-migrations-v3

COPY project /hasura-project
COPY apply.sh /usr/local/bin/apply-hasura-metadata
USER root
RUN chmod 0555 /usr/local/bin/apply-hasura-metadata /hasura-project

ENTRYPOINT ["/bin/sh", "/usr/local/bin/apply-hasura-metadata"]
