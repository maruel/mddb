// Tests that an uploaded file opens in the browser, cannot act as the visitor, and never replaces the offline page.
import { createClient, expect, gotoWithSession, registerUser, test } from "./helpers";

const script = `document.documentElement.setAttribute("data-script", "ran");`;
const html = `<!doctype html><p>Uploaded text</p><script>${script}</script>`;
const svg = `<svg xmlns="http://www.w3.org/2000/svg"><text y="20">Uploaded text</text><script>${script}</script></svg>`;

// Uploads a file to a new page, and returns its signed link with the token of its owner.
async function uploadFile(request: Parameters<typeof registerUser>[0], name: string, mimeType: string, buffer: Buffer) {
  const { token } = await registerUser(request, "uploaded-files");
  const client = createClient(request, token);
  const org = await client.createOrganization({ name: "Uploads" });
  const ws = await client.org(org.id).createWorkspace({ name: "Uploads" });
  const node = await client.ws(ws.id).createPage("0", { title: "Files", content: "" });
  // The SDK has no method for a multipart upload.
  const upload = await request.post(`/api/mddb/v1/workspaces/${ws.id}/nodes/${node.id}/assets`, {
    headers: { Authorization: `Bearer ${token}` },
    multipart: { file: { name, mimeType, buffer } },
  });
  expect(upload.status()).toBe(201);
  const { url } = (await upload.json()) as { url: string };
  return { token, url };
}

for (const { name, mimeType, body } of [
  { name: "page.html", mimeType: "text/html", body: html },
  { name: "drawing.svg", mimeType: "image/svg+xml", body: svg },
]) {
  test(`an uploaded ${name} shows its content but runs no script`, async ({ page, request }) => {
    const { token, url } = await uploadFile(request, name, mimeType, Buffer.from(body));
    // An inline script runs before the load event that goto waits for.
    await gotoWithSession(page, token, url);
    await expect(page.getByText("Uploaded text")).toBeVisible();
    await expect(page.locator(":root")).not.toHaveAttribute("data-script");
  });
}

for (const { name, mimeType, body, tag, link } of [
  { name: "script.js", mimeType: "text/javascript", body: script, tag: "script", link: "src" },
  { name: "style.css", mimeType: "text/css", body: ":root { --uploaded: 1 }", tag: "link", link: "href" },
]) {
  test(`a page does not load an uploaded ${name}`, async ({ page, request }) => {
    const { token, url } = await uploadFile(request, name, mimeType, Buffer.from(body));
    await gotoWithSession(page, token);
    // The policy allows this origin, so the type of the response has to stop it.
    const outcome = await page.evaluate(
      (file) =>
        new Promise((resolve) => {
          const element = document.createElement(file.tag);
          element.onload = () => resolve("loaded");
          element.onerror = () => resolve("refused");
          if (file.tag === "link") element.setAttribute("rel", "stylesheet");
          element.setAttribute(file.link, file.url);
          document.head.append(element);
        }),
      { tag, link, url },
    );
    expect(outcome).toBe("refused");
    await expect(page.locator(":root")).not.toHaveAttribute("data-script");
  });
}

test("an uploaded sound plays when opened", async ({ page, request }) => {
  // One second of silence: 8-bit mono PCM at 8 kHz.
  const samples = 8000;
  const wav = Buffer.alloc(44 + samples, 0x80);
  wav.write("RIFF", 0);
  wav.writeUInt32LE(36 + samples, 4);
  wav.write("WAVEfmt ", 8);
  wav.writeUInt32LE(16, 16);
  wav.writeUInt16LE(1, 20);
  wav.writeUInt16LE(1, 22);
  wav.writeUInt32LE(8000, 24);
  wav.writeUInt32LE(8000, 28);
  wav.writeUInt16LE(1, 32);
  wav.writeUInt16LE(8, 34);
  wav.write("data", 36);
  wav.writeUInt32LE(samples, 40);
  const { token, url } = await uploadFile(request, "silence.wav", "audio/wav", wav);
  await gotoWithSession(page, token, url);
  // The browser's own player loads the file with a second request, which a policy can block.
  await expect(page.locator("video, audio")).toHaveJSProperty("duration", 1);
});

test("an opened upload does not replace the offline page", async ({ browser, request }, testInfo) => {
  const { token, url } = await uploadFile(request, "page.html", "text/html", Buffer.from(html));
  const context = await browser.newContext({ baseURL: testInfo.project.use.baseURL, serviceWorkers: "allow" });
  try {
    const page = await context.newPage();
    await gotoWithSession(page, token);
    await page.waitForFunction(() => navigator.serviceWorker.controller !== null);
    // The worker stores the document of the navigations that it controls.
    await page.reload();
    // The server decodes the path, so a link can also hide its prefix.
    await page.goto(url.replace("/assets/", "/%61ssets/"));
    await expect(page.getByText("Uploaded text")).toBeVisible();
    await context.setOffline(true);
    await page.goto("/");
    await expect(page.locator("#app")).toBeAttached();
  } finally {
    await context.close();
  }
});
