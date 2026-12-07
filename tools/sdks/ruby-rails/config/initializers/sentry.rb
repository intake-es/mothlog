# La configuración de docs/sdks.md: el DSN de Mothlog y la release. El entorno
# no se pone: sentry-ruby toma el de Rails (RAILS_ENV=production en el Dockerfile).
Sentry.init do |config|
  config.dsn = ENV.fetch("SENTRY_DSN")
  config.release = "shop@1.4.0"
  config.breadcrumbs_logger = [:active_support_logger]
end
