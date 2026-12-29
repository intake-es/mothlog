package main

// landings son las páginas con plantilla propia. La primera es la portada.
var landings = []*page{
	{
		Path:        "/",
		Name:        "Mothlog",
		Title:       "Mothlog: self-hosted error tracking for coding agents",
		Description: "Self-hosted error tracking that works with the Sentry SDKs you already use. One Go binary on Postgres or SQLite, with an MCP server for your coding agents.",
		Image:       "og.png",
	},
	{
		Path:        "/migrate-from-sentry/",
		Name:        "Migrate from Sentry",
		Title:       "Migrate from Sentry to Mothlog: DSN, history, source maps",
		Description: "Move from Sentry to Mothlog by changing the DSN. How to import your projects, issues and releases, keep sentry-cli working, and what you give up.",
		Image:       "og-migrate.png",
	},
	{
		Path:        "/error-tracking-mcp-server/",
		Name:        "MCP server for coding agents",
		Title:       "Error tracking with an MCP server for coding agents | Mothlog",
		Description: "Connect Claude Code or any MCP client to your production errors. The agent finds the issue, reads the trace with its code, fixes it and records what it did.",
		Image:       "og-mcp.png",
	},
}

var notFound = &page{
	Path:        "/404.html",
	Name:        "Page not found",
	Title:       "Page not found | Mothlog",
	Description: "This page doesn't exist.",
	Image:       "og.png",
}

// startSections son las secciones del README que forman la guía de inicio.
var startSections = []string{"Quick start", "Connect a coding agent", "Install"}

// guide es lo que la web añade a cada guía: el orden, su título para los
// buscadores y su descripción. El texto es el del Markdown.
type guide struct {
	file        string // docs/<file>.md; vacío, la guía de inicio, que sale del README
	group       string
	name        string // en la navegación; vacío, el título del Markdown
	title       string
	description string
}

var guides = []guide{
	{"", "Start here", "Getting started", "Getting started: run Mothlog with Docker or the binary",
		"Run Mothlog with Docker Compose, send it a first error from a Sentry SDK, connect a coding agent, and install the image or the binary for real."},
	{"sdks", "Send errors", "", "Send errors with the Sentry SDKs and source maps",
		"Set up the Python, JavaScript and Ruby Sentry SDKs with Mothlog, track releases and crash-free sessions, and upload source maps with sentry-cli."},
	{"monitors", "Send errors", "", "Cron and uptime monitoring",
		"Get an alert when a cron job fails, runs late or never starts, and when a website or API stops answering. Check-ins with the Sentry SDKs or sentry-cli."},
	{"import", "Send errors", "", "Import projects and issues from Sentry",
		"Bring your projects, issues with their latest events, releases and deploys from sentry.io or a self-hosted Sentry with mothlog import sentry."},
	{"alerts", "Work on them", "", "Alert rules, webhooks, Linear and GitHub sync",
		"Send alerts to Slack, Linear, email, Discord, Telegram, ntfy, GitHub or a signed webhook, sync issues both ways and get a daily or weekly digest."},
	{"agents", "Work on them", "Connecting an agent", "Connect a coding agent over MCP",
		"Set up Mothlog's MCP server with Claude Code or another client, with OAuth or a token. The tools it offers and the workflow an agent follows."},
	{"api", "Work on them", "", "REST API and search language",
		"Every route of Mothlog's REST API with the scope it needs, how issues are merged and split, and the search language shared by the UI, the API and the MCP."},
	{"configuration", "Run it", "", "Configuration: environment variables and sign-in",
		"Every environment variable Mothlog reads, and how to sign people in with GitHub or any OpenID Connect provider, end their sessions and remove them."},
	{"deploy", "Run it", "", "Deploy to production with Docker",
		"Run Mothlog in production: the Docker image, several replicas, the variables a real deployment needs, memory limits and one-off commands."},
	{"sqlite", "Run it", "", "Run on SQLite: limits and backups",
		"Run Mothlog on a single SQLite file without a database server: its limits, hot backups, and how each Postgres feature works on SQLite."},
	{"ingestion", "Run it", "", "Ingestion: grouping, filters and performance",
		"How Mothlog groups events into issues, filters and samples noisy errors, stores them compressed, and how many events per second it takes."},
	{"cli", "Run it", "", "Command line reference",
		"Create projects and DSNs, API tokens, releases and people from the mothlog command line, on your machine or inside the container."},
	{"metrics", "Run it", "", "Prometheus metrics",
		"Every metric Mothlog exposes at /metrics for Prometheus, and the alerts to start with."},
}
