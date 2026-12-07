# Arranca la app y le hace las peticiones de la prueba a través de toda la pila
# de Rack de Rails, con el middleware de sentry-rails, como llegarían por HTTP.
# Al acabar, Sentry.close manda lo que quede pendiente.
require_relative "config/environment"

app = Rack::MockRequest.new(Rails.application)
# La del usuario y las etiquetas va primero: las otras dos no deben llevarlos.
[
  [:get, "/account/upgrade", 500],
  [:get, "/orders/7/average", 500],
  [:post, "/payments/retry", 202],
].each do |method, path, want|
  status = app.public_send(method, path).status
  puts "#{method.upcase} #{path} -> #{status}"
  abort "#{path}: esperaba #{want}" unless status == want
end

Sentry.close
