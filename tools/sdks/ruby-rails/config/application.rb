require_relative "boot"

require "rails"
require "action_controller/railtie"

# Carga sentry-ruby y sentry-rails, como en una app generada con rails new.
Bundler.require(*Rails.groups)

module Shop
  class Application < Rails::Application
    config.load_defaults 8.1
    config.eager_load = true
    config.secret_key_base = "sdk-test-" + "0" * 64
    config.logger = ActiveSupport::Logger.new($stdout)
    config.log_level = :warn
  end
end
