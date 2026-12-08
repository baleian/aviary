ARG DOCKER_IO=docker.io

FROM ${DOCKER_IO}/library/node:26.13.1-trixie-slim@sha256:e6bedef217677b276c591795e169840edd9096dbf13f29df8ef8d1856b8820bc AS build
ARG NPM_CONFIG_REGISTRY
WORKDIR /src
COPY app/package.json app/package-lock.json app/.npmrc ./
RUN --mount=type=cache,target=/root/.npm npm ci
COPY app .
RUN npm run build

# Serves the app. When the container starts, the image's entrypoint writes
# the server's configuration and the app's settings from the templates and
# the environment.
FROM ${DOCKER_IO}/nginxinc/nginx-unprivileged:1.30.6-alpine-slim@sha256:5d8bb9437d74a600ec5dbf90c035451c724dc33eac8d3a71078f6f8612c345f6
# The API that the server passes the requests under /v1 and /a2a on to, such
# as http://aviary-supervisor.aviary-system. The app calls the API at its own
# address, so without it something in front of the server has to route
# those requests to the API.
ENV AVIARY_API=""
# The client of the identity provider with which people sign in to the app,
# if it is not the one that the API names for command-line tools.
ENV AVIARY_CLIENT_ID=""
COPY --chmod=755 images/app/19-api.envsh /docker-entrypoint.d/
COPY images/app/default.conf.template images/app/config.json.template /etc/nginx/templates/
COPY --from=build /src/dist /usr/share/nginx/html
