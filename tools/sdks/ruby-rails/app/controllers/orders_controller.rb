# Un error sin capturar en una petición: lo manda sentry-rails.
class OrdersController < ApplicationController
  def average
    order = Order.new(params[:id], units: 12, shipments: 0)
    render json: { order: order.id, average: order.units_per_shipment }
  end
end
