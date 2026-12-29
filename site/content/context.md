# KeyError: 'currency'

## Summary

- Issue: 1
- Status: open
- Project: payments-api
- Assignee: backend-agent (token)
- Culprit: payments.refunds in refund_order
- Events: 49; affected users: 29

## Most frequent tags

- release: payments-api@3.2.0 100 % (49)
- provider: acme-pay 100 % (49)
- region: eu 61.2 % (30), us 38.8 % (19)

#### 1. KeyError: 'currency'

- `starlette/routing.py:74` in `app`
- `fastapi/routing.py:214` in `run_endpoint_function`

##### `payments/refunds.py:42` in `refund_order` (app)

```
  39 | async def refund_order(order: Order, amount: Decimal) -> Refund:
  40 |     provider = providers.for_order(order)
  41 |     charge = order.charges[-1]
> 42 |     currency = charge.metadata["currency"]
  43 |     if amount > charge.amount:
  44 |         raise RefundTooLarge(order.id, amount)
  45 |     return await provider.refund(charge.id, amount, currency)
```

### Breadcrumbs

- [query query] SELECT * FROM orders WHERE id = $1
- [payments.refunds log] refund requested order=ord_1042 amount=34.90
