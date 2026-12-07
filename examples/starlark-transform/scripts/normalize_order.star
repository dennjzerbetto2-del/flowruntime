def run(input):
    order = input["order"]
    total = 0
    normalized_lines = []
    for line in order["lines"]:
        quantity = int(line["quantity"])
        unit_price = int(line["unitPriceCents"])
        total += quantity * unit_price
        normalized_lines.append({
            "sku": line["sku"],
            "quantity": quantity,
            "unitPriceCents": unit_price,
        })
    return {
        "orderId": order["id"],
        "lines": normalized_lines,
        "totalCents": total,
    }
