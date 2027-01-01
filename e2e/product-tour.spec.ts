// Captures and composes the product tour video's frames: a page, a table, a voice edit, and the Git history of all three.
//
// Run through scripts/tour_video.py, which encodes the numbered PNG frames that this writes to MDDB_TOUR_DIR.

import { ok } from "node:assert/strict";
import path from "node:path";
import type { Locator, Page } from "@playwright/test";
import { fakeBrowserSpeech, scriptTextGateway, type VoiceTurn } from "@gomodedev/gomode/web/VoicePlaywright";
import { nodeUrl } from "../frontend/src/utils/urls";
import {
  CHECKLIST_REQUESTS,
  checklistTurns,
  enableBrowserVoice,
  NOW,
  openDemoWorkspace,
  TEXT_VOICE,
  uniqueEmail,
} from "./demo-workspace";
import { gate } from "./gomode-fixtures";
import { expect, test } from "./helpers";
import { type Beat, renderTour, stillScale, tourLayouts, type TourTheme, tourThemes } from "./tour";

/** Keeps the microphone silent after the first request until the tour has captured the reply to it. */
async function holdSecondRequest(page: Page) {
  await page.addInitScript(() => {
    interface Recognition {
      onstart: (() => void) | null;
      start(): void;
    }
    const { prototype } = (window as unknown as { SpeechRecognition: { prototype: Recognition } }).SpeechRecognition;
    const { start } = prototype;
    let sessions = 0;
    prototype.start = function () {
      if (++sessions !== 2) return start.call(this);
      setTimeout(() => this.onstart?.());
      Object.assign(window, {
        speakAgain: () => {
          this.onstart = null;
          start.call(this);
        },
      });
    };
  });
  return () => page.evaluate(() => (window as unknown as { speakAgain: () => void }).speakAgain());
}

/** The history shows when the server saved and the unique email of the run; the tour shows the scene's clock. */
async function routeHistory(page: Page) {
  await page.route(/\/nodes\/[^/]+\/history(\?|$)/, async (route) => {
    const response = await route.fetch();
    const versions = (await response.json()) as { history: object[] };
    const json = {
      history: versions.history.map((commit, index) => ({
        ...commit,
        author_email: "alex@example.com",
        timestamp: NOW.getTime() / 1000 - [0, 60, 1560, 90_000][Math.min(index, 3)]!,
      })),
    };
    await route.fulfill({ response, json });
  });
}

for (const [name, layout] of Object.entries(tourLayouts)) {
  const phone = "phone" in layout;

  test.describe(name, () => {
    test.use({
      viewport: layout.window,
      deviceScaleFactor: stillScale(layout),
      colorScheme: "light",
      locale: "en-US",
      timezoneId: "UTC",
    });

    test("generate the product tour", async ({ page, request, baseURL, browser }) => {
      test.setTimeout(900_000);
      // Fail a step that cannot proceed long before the render limit.
      page.setDefaultTimeout(10_000);
      const output = process.env.MDDB_TOUR_DIR;
      ok(output);
      await enableBrowserVoice(page, baseURL!, TEXT_VOICE);
      await fakeBrowserSpeech(page, CHECKLIST_REQUESTS);
      const speakAgain = await holdSecondRequest(page);
      await routeHistory(page);
      // Each turn waits for its question's capture.
      const asked = checklistTurns().map((turn) => {
        const captured = gate();
        const held: VoiceTurn = async (question, tool) => {
          await captured.promise;
          return turn(question, tool);
        };
        return { captured, held };
      });
      await scriptTextGateway(
        page,
        asked.map(({ held }) => held),
      );
      const demo = await openDemoWorkspace(page, request, uniqueEmail());

      const beats: Beat[] = [];
      const still = async () => {
        await expect(page.getByRole("banner").getByRole("status")).toHaveText("Connected");
        const shot = async (colorScheme: TourTheme) => {
          await page.emulateMedia({ colorScheme });
          await expect(page.locator("html")).toHaveCSS("color-scheme", colorScheme);
          // The assistant's activity indicator never ends.
          await page.waitForFunction(() =>
            document.getAnimations().every(({ effect }) => effect?.getComputedTiming().endTime === Infinity),
          );
          return page.screenshot({ animations: "disabled", caret: "hide" });
        };
        return { dark: await shot("dark"), light: await shot("light") };
      };
      const box = async (locator: Locator) => {
        const bounds = await locator.boundingBox();
        ok(bounds, "the tour points at a hidden element");
        return bounds;
      };
      // Clicks after the cursor has travelled, on the still that precedes the click.
      const click = async (locator: Locator, beat: Omit<Beat, "still" | "cursor">, button: "left" | "right") => {
        beats.push({ ...beat, still: await still(), cursor: await box(locator), click: true });
        await locator.click({ button });
        await page.mouse.move(layout.window.width - 1, 0);
      };
      const node = (id: string) => page.getByTestId(`sidebar-node-${id}`);
      // The phone keeps the workspace tree in a drawer.
      const openTree = async (caption: string) => {
        if (phone) await click(page.getByRole("button", { name: "Toggle menu" }), { seconds: 1.1, caption }, "left");
      };

      await page.goto(nodeUrl(demo.workspaceId, undefined, demo.launchPlanId));
      const editor = page.getByTestId("wysiwyg-editor");
      const last = editor.getByText("Update the help center");
      await expect(last).toBeVisible();
      await expect(editor.getByRole("link", { name: "Roadmap", exact: true })).toBeVisible();
      const overlay = page.getByTestId("voice-overlay");
      await expect(overlay.getByRole("button", { name: "Connect voice assistant", exact: true })).toBeVisible();

      beats.push({ still: await still(), seconds: 1.8, caption: "Docs and data in one place" });
      const write = "Write in a visual editor";
      await last.scrollIntoViewIfNeeded();
      const body = { x: 262, y: 200, width: 930 };
      await click(last, { seconds: 1.3, focus: body, caption: write }, "left");
      await page.keyboard.press("End");
      await page.keyboard.press("Enter");
      const added = "Invite the partner teams";
      for (let length = 0; length < added.length; length += 2) {
        await page.keyboard.type(added.slice(length, length + 2));
        beats.push({ still: await still(), seconds: 0.09, focus: body, caption: write, cut: true });
      }

      const markdown = "Every page is a Markdown file";
      await click(page.getByTestId("editor-mode-markdown"), { seconds: 1.5, caption: markdown }, "left");
      await expect(page.getByTestId("markdown-editor")).toBeVisible();
      beats.push({ still: await still(), seconds: 2.4, caption: markdown });
      await click(page.getByTestId("editor-mode-visual"), { seconds: 1, caption: markdown }, "left");

      const tables = "Tables have typed columns";
      await openTree(tables);
      await click(node(demo.roadmapId), { seconds: 1.4, caption: tables }, "left");
      const table = page.locator("table");
      await expect(table.getByText("Shared templates")).toBeVisible();
      beats.push({ still: await still(), seconds: 1.6, caption: tables });
      const row = table.locator("tr").filter({ hasText: "Voice page summaries" });
      const grid = { x: 244, y: 60, width: 950 };
      await click(
        row.getByText("In progress", { exact: true }),
        { seconds: 1.3, focus: grid, caption: tables },
        "left",
      );
      const shipped = page.getByText("Shipped", { exact: true }).last();
      await click(shipped, { seconds: 1.3, focus: grid, caption: tables }, "left");
      await expect(row.getByText("Shipped", { exact: true })).toBeVisible();
      beats.push({ still: await still(), seconds: 0.9, focus: grid, caption: tables });

      const board = "See the same records as a board";
      await click(page.getByRole("button", { name: "By status" }), { seconds: 1.3, caption: board }, "left");
      await expect(page.getByTestId("board-column")).toHaveCount(3);
      const column = page.getByTestId("board-column").last();
      if (phone) await column.scrollIntoViewIfNeeded();
      beats.push({ still: await still(), seconds: 2.6, caption: board });

      const voice = "Ask for an edit by voice";
      await openTree(voice);
      await click(node(demo.launchPlanId), { seconds: 1.3, caption: voice }, "left");
      await expect(last).toBeVisible();
      const walkthrough = editor.locator('.block-row[data-type="task"]', { hasText: "Record the product walkthrough" });
      await click(
        overlay.getByRole("button", { name: "Connect voice assistant", exact: true }),
        {
          seconds: 1.3,
          caption: voice,
        },
        "left",
      );
      const transcript = overlay.getByRole("region", { name: "Transcript", exact: true });
      // The checklist above the conversation.
      const talk = { x: 0, y: layout.window.height, width: 900 };
      const activity = overlay.getByRole("status", { name: "Voice activity", exact: true });
      const replies = ["You still need to", "Done, the product walkthrough is checked off."];
      for (const [index, { captured }] of asked.entries()) {
        await expect(transcript).toContainText(CHECKLIST_REQUESTS[index]!);
        await expect(activity).toContainText("Thinking…");
        await walkthrough.scrollIntoViewIfNeeded();
        beats.push({ still: await still(), seconds: 1.5, focus: talk, caption: voice });
        captured.resolve();
        await expect(transcript).toContainText(replies[index]!);
        await expect(activity).toContainText("Listening…");
        if (index === 1) await expect(walkthrough).toHaveAttribute("data-checked", "true");
        beats.push({ still: await still(), seconds: index === 1 ? 2.8 : 2.2, focus: talk, caption: voice });
        if (index === 0) await speakAgain();
      }

      await click(
        overlay.getByRole("button", { name: "End voice session", exact: true }),
        {
          seconds: 1.2,
          caption: voice,
        },
        "left",
      );
      await expect(overlay.getByRole("button", { name: "Connect voice assistant", exact: true })).toBeVisible();

      const history = "Every edit is a Git commit";
      await openTree(history);
      await click(node(demo.launchPlanId), { seconds: 1.3, caption: history }, "right");
      await click(page.getByTestId("context-menu-history"), { seconds: 1.3, caption: history }, "left");
      await expect(page.getByRole("heading", { name: "Version History" })).toBeVisible();
      beats.push({ still: await still(), seconds: 2.4, caption: history });
      beats.push({ still: beats.at(-1)!.still, seconds: 2.2, caption: "Your pages. Your Git repository." });

      for (const theme of tourThemes) {
        await test.step(theme, () => renderTour(browser, beats, layout, theme, path.join(output, name, theme)));
      }
    });
  });
}
