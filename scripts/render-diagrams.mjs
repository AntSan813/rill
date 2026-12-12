// Render local SVG previews; no app server or provider requests.
import { chromium } from "@playwright/test";
import { readFile, readdir } from "node:fs/promises";
import { resolve, dirname } from "node:path";
import { fileURLToPath } from "node:url";

const root = resolve(process.argv[2] || resolve(dirname(fileURLToPath(import.meta.url)), "../docs/curation"));
async function svgFiles(folder) {
  const paths = [];
  for (const entry of await readdir(folder, { withFileTypes: true })) {
    if (entry.isDirectory()) paths.push(...await svgFiles(resolve(folder, entry.name)));
    else if (entry.name.endsWith(".svg")) paths.push(resolve(folder, entry.name));
  }
  return paths.sort();
}

const browser = await chromium.launch({
  executablePath: process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE_PATH || undefined,
  headless: true,
});
try {
  const page = await browser.newPage({ deviceScaleFactor: 1 });
  await page.route("**/*", route => route.abort());
  for (const file of await svgFiles(root)) {
    const svg = await readFile(file, "utf8");
    await page.setContent(`<style>html,body{margin:0}svg{display:block}</style>${svg}`);
    const dimensions = await page.evaluate(() => {
      const svg = document.querySelector("svg");
      const { width, height } = svg.viewBox.baseVal;
      const errors = [];
      const cards = [...svg.querySelectorAll("rect")].filter(r => r.width.baseVal.value === 432);
      for (const text of svg.querySelectorAll("text")) {
        if (!text.textContent?.trim()) continue;
        const box = text.getBBox();
        if (box.x < 0 || box.y < 0 || box.x + box.width > width || box.y + box.height > height)
          errors.push(`Outside page: ${text.textContent}`);
        const card = cards.find(r => Number(text.getAttribute("x")) === r.x.baseVal.value + 24 &&
          Number(text.getAttribute("y")) > r.y.baseVal.value &&
          Number(text.getAttribute("y")) < r.y.baseVal.value + r.height.baseVal.value);
        if (card && box.x + box.width > card.x.baseVal.value + card.width.baseVal.value - 12)
          errors.push(`Outside card: ${text.textContent}`);
        const owner = text.getAttribute("data-owner");
        if (owner) {
          const container = svg.querySelector(`[id="${owner}"]`);
          if (!container) errors.push(`Missing card: ${owner}`);
          else if (box.x < container.x.baseVal.value || box.y < container.y.baseVal.value ||
            box.x + box.width > container.x.baseVal.value + container.width.baseVal.value - 12 ||
            box.y + box.height > container.y.baseVal.value + container.height.baseVal.value - 8)
            errors.push(`Outside research card: ${text.textContent}`);
        }
      }
      return { width, height, errors };
    });
    if (dimensions.errors.length) throw new Error(`${file}: ${dimensions.errors.join("; ")}`);
    await page.setViewportSize({ width: dimensions.width, height: dimensions.height });
    await page.screenshot({ path: file.replace(/\.svg$/, ".png"), timeout: 15000 });
    console.log(JSON.stringify({ file, ...dimensions }));
  }
} finally {
  await browser.close();
}
