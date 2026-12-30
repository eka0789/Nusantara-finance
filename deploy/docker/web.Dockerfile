# syntax=docker/dockerfile:1
# Reusable multi-stage production Dockerfile for Next.js web portals
# Build with: docker build -f deploy/docker/web.Dockerfile --build-arg APP_DIR=apps/customer-portal .

FROM node:22-alpine AS deps
ARG APP_DIR=apps/customer-portal
WORKDIR /app
COPY ${APP_DIR}/package.json ${APP_DIR}/package-lock.json* ./
RUN npm ci --no-audit --no-fund

FROM node:22-alpine AS builder
ARG APP_DIR=apps/customer-portal
WORKDIR /app
COPY --from=deps /app/node_modules ./node_modules
COPY ${APP_DIR}/ .
ENV NEXT_TELEMETRY_DISABLED=1
RUN npm run build

FROM node:22-alpine AS runner
WORKDIR /app
ENV NODE_ENV=production
ENV NEXT_TELEMETRY_DISABLED=1
RUN addgroup -S -g 10001 web && adduser -S -D -H -u 10001 -G web web
COPY --from=builder --chown=10001:10001 /app/.next ./.next
COPY --from=builder --chown=10001:10001 /app/node_modules ./node_modules
COPY --from=builder --chown=10001:10001 /app/package.json ./package.json
USER 10001:10001
EXPOSE 3000
CMD ["npm", "run", "start"]
