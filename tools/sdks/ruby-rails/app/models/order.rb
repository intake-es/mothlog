class Order
  attr_reader :id

  def initialize(id, units:, shipments:)
    @id = id
    @units = units
    @shipments = shipments
  end

  def units_per_shipment
    @units / @shipments
  end
end
