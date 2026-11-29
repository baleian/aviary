ARG DOCKER_IO=docker.io

FROM ${DOCKER_IO}/library/node:26.13.1-trixie-slim@sha256:e6bedef217677b276c591795e169840edd9096dbf13f29df8ef8d1856b8820bc AS build
ARG NPM_CONFIG_REGISTRY
WORKDIR /src
COPY web/package.json web/package-lock.json web/.npmrc ./
RUN --mount=type=cache,target=/root/.npm npm ci
COPY web .
RUN npm run build

# Serves the web UI. When the container starts, the image's entrypoint writes
# the server's configuration and the web UI's settings from the templates and
# the environment.
FROM ${DOCKER_IO}/nginxinc/nginx-unprivileged:1.30.6-alpine-slim@sha256:5d8bb9437d74a600ec5dbf90c035451c724dc33eac8d3a71078f6f8612c345f6
# The API that the server passes /v1 requests on to, such as
# http://aviary-supervisor.aviary-system. If empty, the server serves only
# the web UI: something in front of it routes /v1 to the API, or the browser
# calls the API at AVIARY_PUBLIC_API.
ENV AVIARY_API=""
# The address at which the browser calls the API, if it is not the web UI's
# address, such as https://api.example.com. The API has to allow the web UI's
# origin.
ENV AVIARY_PUBLIC_API=""
# The OpenID Connect issuer and client that the web UI signs users in with,
# and the scopes that it asks for, separated by spaces: if empty,
# "openid profile email". Without an issuer nobody signs in.
ENV AVIARY_OIDC_ISSUER="" AVIARY_OIDC_CLIENT_ID="" AVIARY_OIDC_SCOPES=""
# Whether the web UI loads the images that agents show from other sites,
# over HTTPS: true or false. Such a site sees who reads the conversation.
ENV AVIARY_REMOTE_IMAGES="true"
COPY --chmod=755 images/web/19-api.envsh images/web/19-images.envsh /docker-entrypoint.d/
COPY images/web/default.conf.template images/web/config.json.template /etc/nginx/templates/
COPY --from=build /src/dist /usr/share/nginx/html
