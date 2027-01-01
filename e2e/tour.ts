// Composes the product tour: a timeline of interface stills with a camera, a cursor, captions, and a phone frame, rendered frame by frame.
import type { Browser } from "@playwright/test";
import { copyFileSync, mkdirSync } from "node:fs";
import path from "node:path";

interface Box {
  x: number;
  y: number;
  width: number;
  height: number;
}

export const tourThemes = ["light", "dark"] as const;
export type TourTheme = (typeof tourThemes)[number];

/** One stretch of the timeline. Coordinates are CSS pixels in the captured window. */
export interface Beat {
  /** PNG of the interface in each theme of the layout's window, at stillScale times its size. */
  still: Record<TourTheme, Buffer>;
  seconds: number;
  caption: string;
  /** The region that the camera frames; the whole window without one. */
  focus?: Omit<Box, "height">;
  /** The element that the cursor reaches before the beat ends. */
  cursor?: Box;
  /** Presses the cursor at the end of the beat. */
  click?: boolean;
  /** Replaces the previous still at once instead of fading. */
  cut?: boolean;
}

interface Layout {
  /** The captured browser window. */
  window: { width: number; height: number };
  /** The caption sits above the window, because a player's button covers the bottom of the video. */
  margin: number;
  top: number;
  bottom: number;
  caption: number;
  maxZoom: number;
  /** The phone around the window: its bezel, and the system's status and gesture bars, which hold its round corners. */
  phone?: { bezel: number; status: number; gesture: number; radius: number };
}

/** Portrait shows the app on a phone, near its real size for a visitor on a phone, so its camera never moves. */
export const tourLayouts = {
  landscape: { window: { width: 1200, height: 700 }, margin: 40, top: 76, bottom: 24, caption: 30, maxZoom: 1.3 },
  portrait: {
    window: { width: 360, height: 640 },
    margin: 15,
    top: 83,
    bottom: 35,
    caption: 17,
    maxZoom: 1,
    phone: { bezel: 7, status: 30, gesture: 18, radius: 25 },
  },
} satisfies Record<string, Layout>;

/** The canvas is the website's surface. bottomBar is the app's voice bar, which the gesture bar continues. */
const palettes = {
  light: {
    canvas: "#ecebf6",
    bezel: "#1e1b3a",
    bottomBar: "#f6f6fe",
    window: "#4338ca",
    status: "#ffffff",
    gesture: "#1e1b3a",
    text: "#1e1b3a",
    press: "#4f46e5",
    shadow: "rgb(16 24 40 / 0.22)",
  },
  dark: {
    canvas: "#22213f",
    bezel: "#5a578a",
    bottomBar: "#20203b",
    window: "#383479",
    status: "#ffffff",
    gesture: "#eceaf8",
    text: "#eceaf8",
    press: "#a5b4fc",
    shadow: "rgb(0 0 0 / 0.55)",
  },
};
const draft = process.env.MDDB_TOUR_DRAFT === "1";
const frameScale = draft ? 1 : 2;
const framesPerSecond = Number(process.env.MDDB_TOUR_FRAME_RATE);
/** Keeps the closest camera sharp in the final video; a draft trades that for speed. */
export const stillScale = (layout: Layout) => (draft ? 1 : frameScale * layout.maxZoom);
const focusMargin = 12;
const cameraSeconds = 0.8;
const fadeSeconds = 0.15;
const cursorSeconds = 0.8;
const pressSeconds = 0.3;

const ease = (value: number) => {
  const t = Math.min(1, Math.max(0, value));
  return t * t * (3 - 2 * t);
};
const mix = (from: number, to: number, t: number) => from + (to - from) * t;

interface Camera {
  zoom: number;
  x: number;
  y: number;
}

/** Fits the width of a region from its top, without showing past the window. */
function cameraFor({ window, maxZoom }: Layout, focus: Beat["focus"]): Camera {
  if (!focus || maxZoom === 1) return { zoom: 1, x: 0, y: 0 };
  const zoom = Math.min(maxZoom, window.width / (focus.width + 2 * focusMargin));
  const place = (start: number, size: number) => Math.min(size - size / zoom, Math.max(0, start - focusMargin));
  return { zoom, x: place(focus.x, window.width), y: place(focus.y, window.height) };
}

// Material Symbols: signal_cellular_alt, wifi, and battery_full.
const statusIcons = [
  "M200-160v-240h120v240H200Zm240 0v-440h120v440H440Zm240 0v-640h120v640H680Z",
  "M480-120q-42 0-71-29t-29-71q0-42 29-71t71-29q42 0 71 29t29 71q0 42-29 71t-71 29ZM254-346l-84-86q59-59 138.5-93.5T480-560q92 0 171.5 35T790-430l-84 84q-44-44-102-69t-124-25q-66 0-124 25t-102 69ZM84-516 0-600q92-94 215-147t265-53q142 0 265 53t215 147l-84 84q-77-77-178.5-120.5T480-680q-116 0-217.5 43.5T84-516Z",
  "M320-80q-17 0-28.5-11.5T280-120v-640q0-17 11.5-28.5T320-800h80v-80h160v80h80q17 0 28.5 11.5T680-760v640q0 17-11.5 28.5T640-80H320Z",
].map((icon) => `<svg viewBox="0 -960 960 960"><path d="${icon}" /></svg>`);

const phoneStage = `<div id="phone">
  <div id="status"><span>12:00</span><i></i><span>${statusIcons.join("")}</span></div>
  <div id="gesture"><i></i></div>
</div>`;

const canvasOf = ({ window, margin, top, bottom }: Layout) => ({
  width: window.width + 2 * margin,
  height: top + window.height + bottom,
});

function stage(layout: Layout, theme: TourTheme): string {
  const { window, margin, top, caption, phone } = layout;
  const canvas = canvasOf(layout);
  const palette = palettes[theme];
  // The phone starts below the caption, and its bezel and status bar above the window.
  const captionHeight = phone ? top - phone.bezel - phone.status : top;
  const phoneStyle = phone
    ? `#phone {
    position: absolute; box-sizing: border-box; left: ${margin - phone.bezel}px; top: ${captionHeight}px;
    width: ${window.width + 2 * phone.bezel}px;
    height: ${window.height + phone.status + phone.gesture + 2 * phone.bezel}px;
    display: flex; flex-direction: column; justify-content: space-between; overflow: hidden;
    border: ${phone.bezel}px solid ${palette.bezel}; border-radius: ${phone.radius}px; background: ${palette.window};
    /* It fades out before the canvas ends, which would otherwise cut it into a visible edge. */
    box-shadow: 0 2px 7px ${palette.shadow};
    color: ${palette.status}; font: 600 12px "DejaVu Sans";
  }
  #status { height: ${phone.status}px; padding: 0 16px; display: flex; align-items: center; justify-content: space-between; }
  #status span { width: 60px; display: flex; gap: 2px; }
  #status span:last-child { justify-content: end; }
  #status i { width: 11px; height: 11px; border-radius: 50%; background: #000; }
  #status svg { width: 15px; height: 15px; fill: currentcolor; }
  #gesture { height: ${phone.gesture}px; display: grid; place-items: center; background: ${palette.bottomBar}; }
  #gesture i { width: 108px; height: 4px; border-radius: 2px; background: ${palette.gesture}; }`
    : "";
  return `<!doctype html>
<meta charset="utf-8" />
<style>
  body { margin: 0; width: ${canvas.width}px; height: ${canvas.height}px; overflow: hidden; background: ${palette.canvas}; }
  #window {
    position: absolute; left: ${margin}px; top: ${top}px; width: ${window.width}px; height: ${window.height}px;
    overflow: hidden; background: ${palette.window};
    ${phone ? "" : `border-radius: 12px; box-shadow: 0 8px 32px ${palette.shadow};`}
  }
  ${phoneStyle}
  #scene { position: absolute; inset: 0; transform-origin: 0 0; }
  #scene img { position: absolute; width: ${window.width}px; height: ${window.height}px; }
  /* A phone has no cursor, only the mark of a tap. */
  #cursor { position: absolute; width: 26px; margin: -2px 0 0 -4px; display: ${phone ? "none" : "block"}; }
  #press { position: absolute; width: 44px; height: 44px; margin: -22px; border-radius: 50%; background: ${palette.press}; }
  #caption {
    position: absolute; left: 0; right: 0; top: 0; text-align: center;
    color: ${palette.text}; font: 700 ${caption}px/${captionHeight}px "DejaVu Sans";
  }
</style>
${phone ? phoneStage : ""}
<div id="window">
  <div id="scene"></div>
  <div id="press"></div>
  <svg id="cursor" viewBox="0 0 24 32"><path d="M2 2v23l6-5 4 9 4-2-4-9h8z" fill="#1e1b3a" stroke="#fff" stroke-width="2" /></svg>
</div>
<div id="caption"></div>`;
}

/** Writes the timeline in one theme to numbered PNG frames in directory. */
export async function renderTour(
  browser: Browser,
  beats: Beat[],
  layout: Layout,
  theme: TourTheme,
  directory: string,
): Promise<void> {
  mkdirSync(directory, { recursive: true });
  const context = await browser.newContext({ viewport: canvasOf(layout), deviceScaleFactor: frameScale });
  const page = await context.newPage();
  await page.setContent(stage(layout, theme));
  await page.evaluate(
    async (stills) => {
      const images = stills.map((data) => {
        const image = new Image();
        image.src = `data:image/png;base64,${data}`;
        return image;
      });
      await Promise.all([document.fonts.ready, ...images.map((image) => image.decode())]);
      Object.assign(window, { tourImages: images });
    },
    beats.map((beat) => beat.still[theme].toString("base64")),
  );

  let camera = cameraFor(layout, beats[0]?.focus);
  let pointer = { x: layout.window.width * 0.7, y: layout.window.height * 0.8 };
  let frame = 0;
  let elapsed = 0;
  let previous = "";
  for (const [index, beat] of beats.entries()) {
    const from = camera;
    const start = pointer;
    const target = cameraFor(layout, beat.focus);
    const goal = beat.cursor && {
      x: beat.cursor.x + Math.min(beat.cursor.width / 2, 340),
      y: beat.cursor.y + beat.cursor.height / 2,
    };
    elapsed += beat.seconds;
    // Round the running total, so short beats do not drift.
    const end = Math.round(elapsed * framesPerSecond);
    const count = end - frame;
    for (let step = 0; step < count; step++, frame++) {
      const seconds = step / framesPerSecond;
      const left = (count - step) / framesPerSecond;
      // The camera waits for the fade: two layouts that move while they blend leave ghosts.
      const move = ease((seconds - fadeSeconds) / cameraSeconds);
      camera = {
        zoom: mix(from.zoom, target.zoom, move),
        x: mix(from.x, target.x, move),
        y: mix(from.y, target.y, move),
      };
      if (goal) {
        const travel = ease(1 - (left - pressSeconds) / cursorSeconds);
        pointer = { x: mix(start.x, goal.x, travel), y: mix(start.y, goal.y, travel) };
      }
      const state = {
        before: Math.max(0, index - 1),
        after: index,
        fade: beat.cut || index === 0 ? 1 : ease(seconds / fadeSeconds),
        camera,
        pointer: { x: (pointer.x - camera.x) * camera.zoom, y: (pointer.y - camera.y) * camera.zoom },
        press: beat.click && left < pressSeconds ? 1 - left / pressSeconds : 0,
        caption: beat.caption,
      };
      const file = path.join(directory, `frame-${String(frame).padStart(5, "0")}.png`);
      const key = JSON.stringify(state);
      if (key === previous) {
        copyFileSync(path.join(directory, `frame-${String(frame - 1).padStart(5, "0")}.png`), file);
        continue;
      }
      previous = key;
      await page.evaluate((value) => {
        const images = (window as unknown as { tourImages: HTMLImageElement[] }).tourImages;
        const scene = document.getElementById("scene")!;
        const before = images[value.before]!;
        const after = images[value.after]!;
        before.style.opacity = "1";
        after.style.opacity = String(value.fade);
        scene.replaceChildren(...(value.fade < 1 ? [before, after] : [after]));
        scene.style.transform = `scale(${value.camera.zoom}) translate(${-value.camera.x}px, ${-value.camera.y}px)`;
        const cursor = document.getElementById("cursor")!;
        const press = document.getElementById("press")!;
        for (const element of [cursor, press]) {
          element.style.left = `${value.pointer.x}px`;
          element.style.top = `${value.pointer.y}px`;
        }
        press.style.opacity = String(value.press && 0.45 * (1 - value.press));
        press.style.transform = `scale(${0.4 + value.press})`;
        document.getElementById("caption")!.textContent = value.caption;
      }, state);
      await page.screenshot({ path: file });
    }
  }
  await context.close();
}
