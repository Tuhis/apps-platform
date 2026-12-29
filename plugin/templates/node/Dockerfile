FROM node:24-slim
WORKDIR /app
# Dependencies first, so that they fail or succeed before the app does.
COPY package.json package-lock.json* ./
RUN npm install --omit=dev --no-audit --no-fund
COPY . .
USER node
CMD ["node", "server.js"]
