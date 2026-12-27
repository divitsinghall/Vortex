# Vortex dashboard

The web page of [Vortex](../README.md), built with Next.js. You write a JavaScript function, run it, and see its console output live. The server part passes calls on to the API and adds the API token, so the browser never gets it.

The main README starts everything with Docker. To work on the dashboard itself, you need Node 22 or newer. Run this in this folder:

```bash
docker compose up --build -d backend   # the API, on port 8080
npm ci
npm run dev                            # the dashboard, on http://localhost:3000
```

If the dashboard container is running, stop it first with `docker compose stop frontend`, because it uses the same port.
