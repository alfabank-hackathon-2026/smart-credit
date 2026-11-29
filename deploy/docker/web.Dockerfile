FROM node:22.12.0-alpine AS build
WORKDIR /src/web
COPY web/package.json web/package-lock.json ./
RUN npm ci --no-audit --no-fund
COPY web/ ./
COPY pkg/assistanthelp/question-policy.json /src/pkg/assistanthelp/
COPY pkg/demodata/companies.json pkg/demodata/servicing.json /src/pkg/demodata/
COPY demo/jury-documents/ /src/demo/jury-documents/
ARG VITE_AGENT_SCENARIO_CASES
ARG VITE_LOCAL_DEMO_LOGIN=false
ARG VITE_ASSISTANT_ADVISOR_ENABLED=true
RUN npm run build

FROM nginx:1.30.6-alpine
COPY deploy/nginx/web.conf /etc/nginx/nginx.conf
COPY --from=build /src/web/dist /usr/share/nginx/html
EXPOSE 8080
