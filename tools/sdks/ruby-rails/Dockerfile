# Una app Rails mínima (solo railties y actionpack) con sentry-ruby y
# sentry-rails. Con SENTRY_DSN, `docker run` le hace sus peticiones y acaba.
FROM ruby:4.0-slim@sha256:a8dbaa17068941812c9eeee3cfccf8ee4e46ca862eb70edf12659bc261b49f57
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
