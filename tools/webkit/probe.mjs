// Probe what this WebKit build supports (MSE / ManagedMediaSource / H.264).
import { webkit, devices } from "playwright";

const browser = await webkit.launch();
const ctx = await browser.newContext({ ...devices["iPhone 15"] });
const page = await ctx.newPage();
await page.goto("about:blank");
console.log(await page.evaluate(() => ({
  ua: navigator.userAgent,
  MediaSource: typeof window.MediaSource,
  ManagedMediaSource: typeof window.ManagedMediaSource,
  avcMS: window.MediaSource ? MediaSource.isTypeSupported('video/mp4; codecs="avc1.42C01F"') : null,
  avcMMS: window.ManagedMediaSource ? ManagedMediaSource.isTypeSupported('video/mp4; codecs="avc1.42C01F"') : null,
  touch: "ontouchstart" in window,
  cornerShape: CSS.supports("corner-shape", "squircle"),
  backdrop: CSS.supports("backdrop-filter", "blur(2px)") || CSS.supports("-webkit-backdrop-filter", "blur(2px)"),
})));
await browser.close();
