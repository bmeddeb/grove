import type { Node as PMNode } from "prosemirror-model";
import type { NodeView } from "prosemirror-view";

export type ImageAssetResolver = (
  assetId: string, signal: AbortSignal,
) => string | Blob | null | undefined | Promise<string | Blob | null | undefined>;

function imageURL(source: string, doc: Document): string | null {
  if (!source.trim() || /[\u0000-\u001f\u007f]/.test(source)) return null;
  const url = new URL(source, doc.baseURI);
  if (url.username || url.password || !["http:", "https:", "blob:"].includes(url.protocol)) return null;
  return url.href;
}

export function imageNodeView(
  node: PMNode, doc: Document, resolveImage: ImageAssetResolver, retryLoads: Set<(assetId: string) => void>,
): NodeView {
  const { id, assetId, alt } = node.attrs;
  const dom = doc.createElement("figure");
  dom.className = "grove-doc-image";
  dom.dataset.id = id;
  const fallback = alt || "Image unavailable";
  dom.textContent = fallback;
  const objectURLs = doc.defaultView?.URL;
  let objectURL: string | undefined;
  let request: AbortController | undefined;
  let loaded = false;

  function releaseURL(): void {
    if (!objectURL) return;
    objectURLs?.revokeObjectURL(objectURL);
    objectURL = undefined;
  }

  async function load(): Promise<void> {
    request?.abort();
    releaseURL();
    dom.textContent = fallback;
    const controller = new AbortController();
    request = controller;
    try {
      const source = await resolveImage(assetId, controller.signal);
      if (!source || controller.signal.aborted) return;
      const src = typeof source === "string"
        ? imageURL(source, doc)
        : (objectURL = objectURLs?.createObjectURL(source));
      if (!src) return;
      const image = doc.createElement("img");
      image.alt = alt;
      image.draggable = false;
      image.referrerPolicy = "no-referrer";
      image.addEventListener("load", () => {
        if (!controller.signal.aborted) loaded = true;
      }, { once: true });
      image.addEventListener("error", () => {
        if (controller.signal.aborted) return;
        loaded = false;
        dom.textContent = fallback;
        releaseURL();
      }, { once: true });
      image.src = src;
      dom.replaceChildren(image);
    } catch {
      // A resolver failure leaves the alt text visible and does not change the model.
      if (!controller.signal.aborted) releaseURL();
    }
  }

  const retry = (confirmedAssetId: string) => {
    if (confirmedAssetId === assetId && !loaded) void load();
  };
  retryLoads.add(retry);
  void load();
  return {
    dom,
    destroy() {
      retryLoads.delete(retry);
      request?.abort();
      releaseURL();
    },
  };
}
