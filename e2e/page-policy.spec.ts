// Tests that the web interface runs no script of its content, and still shows what Markdown embeds.
import { createClient, expect, gotoWithSession, registerUser, test } from "./helpers";

const pixel =
  "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg==";

test("a script that reaches the page does not run", async ({ page, request, policyViolations }) => {
  const { token } = await registerUser(request, "page-policy");
  await gotoWithSession(page, token);
  await expect(page.locator("#app")).not.toBeEmpty();
  // What a payload could do once it is past the sanitizer.
  await page.evaluate((src) => {
    const holder = document.createElement("div");
    holder.innerHTML = `<img src="${src}" onload="document.documentElement.dataset.attribute = 'ran'">`;
    document.body.append(holder);
    for (const attributes of [
      { textContent: "document.documentElement.dataset.inline = 'ran'" },
      { src: "data:text/javascript,document.documentElement.dataset.data='ran'" },
      { src: "https://attacker.example.com/script.js" },
    ])
      document.body.append(Object.assign(document.createElement("script"), attributes));
  }, pixel);
  await expect.poll(() => policyViolations.length).toBe(4);
  await expect(page.locator(":root")).not.toHaveAttribute("data-attribute");
  await expect(page.locator(":root")).not.toHaveAttribute("data-inline");
  await expect(page.locator(":root")).not.toHaveAttribute("data-data");
  policyViolations.length = 0;
});

test("a page shows images of other sites, and its version preview keeps style attributes", async ({
  page,
  request,
}) => {
  const { token } = await registerUser(request, "page-policy-markdown");
  const client = createClient(request, token);
  const org = await client.createOrganization({ name: "Policy" });
  const ws = await client.org(org.id).createWorkspace({ name: "Policy" });
  const node = await client.ws(ws.id).createPage("0", {
    title: "Images",
    content: '![Remote](https://images.example.com/pixel.png)\n\n<span style="color: rgb(1, 2, 3)">Styled</span>',
  });
  await page.route("https://images.example.com/pixel.png", (route) =>
    route.fulfill({ contentType: "image/png", body: Buffer.from(pixel.split(",")[1]!, "base64") }),
  );
  await gotoWithSession(page, token, `/w/${ws.id}/${node.id}`);
  await expect(page.getByRole("img", { name: "Remote" })).toHaveJSProperty("naturalWidth", 1);
  await page.getByTestId(`sidebar-node-${node.id}`).click({ button: "right" });
  await page.getByTestId("context-menu-history").click();
  await page.locator('li[class*="historyItem"]').click();
  // Only the preview renders the HTML of the page.
  await expect(page.locator('[class*="previewContent"] span', { hasText: "Styled" })).toHaveCSS(
    "color",
    "rgb(1, 2, 3)",
  );
});
