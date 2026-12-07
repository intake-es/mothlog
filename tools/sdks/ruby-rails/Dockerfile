# Una app Rails mínima (solo railties y actionpack) con sentry-ruby y
# sentry-rails. Con SENTRY_DSN, `docker run` le hace sus peticiones y acaba.
FROM ruby:4.0-slim@sha256:ccc3afdcf3fdf474e7faea6b82ee071e5744c1c045bbf126cc9ecd407f8ce0df
WORKDIR /app
ENV RAILS_ENV=production BUNDLE_DEPLOYMENT=1 BUNDLE_WITHOUT=development:test
COPY Gemfile Gemfile.lock ./
# Algunas gemas (io-console, racc, bigdecimal…) se compilan al instalarlas.
RUN apt-get update -qq && apt-get install -y --no-install-recommends build-essential && \
    bundle install && \
    apt-get purge -y build-essential && apt-get autoremove -y && rm -rf /var/lib/apt/lists/*
COPY . .
USER nobody
CMD ["ruby", "enviar.rb"]
