# Un error sin capturar con el usuario y las etiquetas que pone la app.
class AccountsController < ApplicationController
  PLANS = { "free" => 0, "pro" => 20 }.freeze

  before_action :set_sentry_context

  def upgrade
    render json: { price: PLANS.fetch("enterprise") }
  end

  private

  def set_sentry_context
    Sentry.set_user(id: "42", email: "ana@example.com", username: "ana")
    Sentry.set_tags(plan: "pro", feature: "upgrade")
  end
end
