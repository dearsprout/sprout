import { test } from "node:test";
import assert from "node:assert/strict";
import { feedImageSource, feedPictures } from "../src/lib/feed-image.ts";

const origin = "http://192.0.2.1:8780";

test("any picture on the service's own origin is shown, as iOS", () => {
  assert.equal(feedImageSource("/api/v1/sessions/s/artifacts/a/content", origin), "/api/v1/sessions/s/artifacts/a/content");
  assert.equal(feedImageSource("/api/v1/feed/assets/p.png?revision=3", origin), "/api/v1/feed/assets/p.png?revision=3");
  assert.equal(feedImageSource("http://192.0.2.1:8780/media/x.jpg", origin), "/media/x.jpg");
  assert.equal(feedImageSource("media/x.jpg", origin), "/media/x.jpg");
});

test("other origins, credentials, fragments, the root and control characters show nothing", () => {
  for (const value of ["https://example.com/x.png", "//example.com/x.png", "http://192.0.2.1:9999/x.png",
    "http://u:p@192.0.2.1:8780/x.png", "/x.png#top", "/", "", null, undefined, "/x\\y.png", "/x\n.png", "javascript:alert(1)", "data:image/png;base64,AA"]) {
    assert.equal(feedImageSource(value, origin), undefined, String(value));
  }
});

test("gallery preserves order, supports covers, rejects foreign images and caps at three", () => {
  assert.deepEqual(feedPictures({}, origin), []);
  assert.deepEqual(feedPictures({ imageUrl: "/cover" }, origin), ["/cover"]);
  assert.deepEqual(feedPictures({ imageUrls: ["/a", "/a", "https://example.org/b", "/b", "/c", "/d"] }, origin), ["/a", "/b", "/c"]);
});
