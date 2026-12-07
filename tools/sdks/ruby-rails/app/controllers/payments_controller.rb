# Un mensaje a mano, sin excepción.
class PaymentsController < ApplicationController
  def retry_charge
    Sentry.capture_message("Payment provider answered 503, retrying the charge", level: :warning)
    head :accepted
  end
end
