import { expect, test } from "@playwright/test";
import { readFile } from "node:fs/promises";

test("reads a Russian and English raster scan and an image-only PDF entirely on the application origin", async ({ page, context, browserName }) => {
  test.skip(browserName !== "chromium", "Printing the image-only PDF fixture requires Chromium.");
  const nginx = await readFile(new URL("../../deploy/nginx/web.conf", import.meta.url), "utf8");
  const workerPolicy = nginx.split("location = /assets/document-ocr-v1/worker.min.js")[1].match(/Content-Security-Policy "([^"]+)"/)![1];
  await context.route("**/assets/document-ocr-v1/worker.min.js", async route => {
    const response = await route.fetch();
    await route.fulfill({ response, headers: { ...response.headers(), "content-security-policy": workerPolicy } });
  });
  await page.goto("/");
  const origin = new URL(page.url()).origin;
  const requests: string[] = [];
  context.on("request", request => {
    if (/^https?:/.test(request.url()) && (new URL(request.url()).origin !== origin || request.method() !== "GET")) requests.push(request.url());
  });
  const image = await page.evaluate(() => {
    const canvas = document.createElement("canvas");
    canvas.width = 1000;
    canvas.height = 240;
    const ctx = canvas.getContext("2d")!;
    ctx.fillStyle = "white";
    ctx.fillRect(0, 0, canvas.width, canvas.height);
    ctx.fillStyle = "black";
    ctx.font = "bold 44px Arial";
    ctx.fillText("Банковская выписка", 45, 85);
    ctx.fillText("Bank statement 1234567890", 45, 165);
    return { jpeg: canvas.toDataURL("image/jpeg"), png: canvas.toDataURL("image/png") };
  });
  const print = await context.newPage();
  await print.setContent(`<style>@page{size:1000px 240px;margin:0}body{margin:0}img{display:block;width:100%}</style><img src="${image.jpeg}">`);
  await print.locator("img").evaluate(img => (img as HTMLImageElement).decode());
  const pdf = await print.pdf({ preferCSSPageSize: true, printBackground: true });
  await print.close();
  const results = await page.evaluate(async input => {
    const modulePath = "/src/assistant/documentText.ts";
    const { extractDocumentText } = await import(modulePath) as typeof import("../src/assistant/documentText");
    const all = [];
    for (const [name, base64] of input) {
      const bytes = Uint8Array.from(atob(base64), c => c.charCodeAt(0));
      all.push(await extractDocumentText(name, new Blob([bytes])));
    }
    return all;
  }, [["statement.jpg", image.jpeg.split(",")[1]], ["statement.png", image.png.split(",")[1]], ["scan.pdf", pdf.toString("base64")]]);
  for (const result of results) {
    expect(result.pages[0].text).toMatch(/Банковская выписка/i);
    expect(result.pages[0].text).toMatch(/Bank statement 1234567890/i);
    expect(result.requiresManualVerification).toBe(true);
    expect(result.warnings.join(" ")).toContain("с оригиналом");
  }
  expect(results[2].pages[0].place).toBe("стр. 1 (OCR)");
  expect(requests).toEqual([]);
});
