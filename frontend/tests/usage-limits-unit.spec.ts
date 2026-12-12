import { expect,test } from "@playwright/test";
import { budgetInput,dollarBudget,resetsIn,timezoneChangeNote } from "../src/lib/usage-limits";

test("weekly dollar fields preserve micro-dollar precision and reject unsupported values",()=>{
 for(const value of [0,1,999999,3_450_000,Number.MAX_SAFE_INTEGER])expect(dollarBudget(budgetInput(value),0,"Limit")).toBe(value);
 for(const value of ["-1","1.0000001","NaN","1e3","9007199254.740992"])expect(()=>dollarBudget(value,0,"Limit")).toThrow();
});

test("pending timezone note names the reset in the still-active timezone",()=>{
 expect(timezoneChangeNote("2026-10-19T00:00:00Z","UTC")).toBe("Takes effect after the reset on Oct 19, 2026, 12:00 AM (UTC).");
 expect(timezoneChangeNote("2026-11-02T05:00:00Z","America/New_York")).toBe("Takes effect after the reset on Nov 2, 2026, 12:00 AM (America/New_York).");
});
test("reset countdown shows days and hours and reaches zero without going negative",()=>{
 const now=Date.parse("2026-10-15T12:00:00Z");
 expect(resetsIn("2026-10-19T00:00:00Z",now)).toBe("3d 12h");
 expect(resetsIn("2026-10-15T12:01:00Z",now)).toBe("1h");
 expect(resetsIn("2026-10-15T11:59:00Z",now)).toBe("0h");
});
