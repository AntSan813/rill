import { expect, test } from "@playwright/test";
import { formatMicroUSD, formatRateUSD, formatUSD } from "../src/lib/money";

test("dollar amounts show two decimals and distinguish sub-cent amounts from zero", () => {
  const amounts = [0, -0, .000001, .009999, .01, .0345, .278127, 4.72, 1234.5, -.000001, -4.72];
  expect(amounts.map(formatUSD)).toEqual(["$0.00", "$0.00", "<$0.01", "<$0.01", "$0.01", "$0.03", "$0.28", "$4.72", "$1,234.50", "<$0.01", "-$4.72"]);
});

test("micro-dollar amounts use the same dollar display", () => {
  const amounts = [0, 1, 9999, 10000, 100001, 278127, 4_720_000];
  expect(amounts.map(formatMicroUSD)).toEqual(["$0.00", "<$0.01", "<$0.01", "$0.01", "$0.10", "$0.28", "$4.72"]);
});

test("per-unit model rates keep their configured precision", () => {
  expect([0, -0, .0075, .042, .075, .125, 9, 10.5].map(formatRateUSD)).toEqual(["$0.00", "$0.00", "$0.0075", "$0.042", "$0.075", "$0.125", "$9.00", "$10.50"]);
});
