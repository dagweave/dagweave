# Frontend image: build the Next.js app and run the standalone Node SSR server.
FROM node:26-alpine AS build
WORKDIR /app
COPY package.json package-lock.json ./
RUN npm ci
COPY . .
# Next bakes the /api rewrite destination into routes-manifest.json at build time.
ARG API_INTERNAL_BASE=http://localhost:8080
ENV API_INTERNAL_BASE=$API_INTERNAL_BASE
RUN npm run build

FROM node:26-alpine AS runtime
WORKDIR /app
ENV NODE_ENV=production \
    PORT=3000 \
    HOSTNAME=0.0.0.0

# Next's standalone output ships server.js plus a minimal node_modules. The
# static assets and public/ must sit alongside it in the layout Next expects.
COPY --from=build --chown=node:node /app/.next/standalone ./
COPY --from=build --chown=node:node /app/.next/static ./.next/static
COPY --from=build --chown=node:node /app/public ./public

USER node
EXPOSE 3000
CMD ["node", "server.js"]
