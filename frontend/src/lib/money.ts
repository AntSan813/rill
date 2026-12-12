const dollars = new Intl.NumberFormat("en-US", { style: "currency", currency: "USD", minimumFractionDigits: 2, maximumFractionDigits: 2 });

export const formatUSD = (value: number) => value !== 0 && Math.abs(value) < .01 ? "<$0.01" : dollars.format(value === 0 ? 0 : value);
export const formatMicroUSD = (value: number) => formatUSD(value / 1_000_000);
// Per-unit model rates are configuration: rounding 0.075 to $0.08 would misstate the price.
const rate = new Intl.NumberFormat("en-US", { style: "currency", currency: "USD", minimumFractionDigits: 2, maximumFractionDigits: 6 });
export const formatRateUSD = (value: number) => rate.format(value === 0 ? 0 : value);
