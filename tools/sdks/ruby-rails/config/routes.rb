Rails.application.routes.draw do
  get "orders/:id/average", to: "orders#average"
  post "payments/retry", to: "payments#retry_charge"
  get "account/upgrade", to: "accounts#upgrade"
end
