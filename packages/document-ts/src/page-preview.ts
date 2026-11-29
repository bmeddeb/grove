import type { EditorView } from "prosemirror-view";
import type { PageSetup } from "./document.js";

const points = (twips: number) => `${twips / 20}pt`;

// The body remains one ProseMirror view. The preview gives it paper dimensions
// and margins, with header/footer text outside the contenteditable surface.
export class PagePreview {
  private page?: { frame: HTMLElement; header: HTMLElement; footer: HTMLElement };

  constructor(private readonly view: EditorView) {}

  update(setup?: PageSetup): void {
    const body = this.view.dom;
    if (!setup) {
      if (this.page) {
        const focused = this.view.hasFocus();
        this.page.frame.before(body);
        this.destroy();
        if (focused) this.view.focus();
      }
      return;
    }

    if (!this.page) {
      const doc = body.ownerDocument;
      const frame = doc.createElement("section");
      frame.className = "grove-page-preview";
      frame.setAttribute("aria-label", "Document page preview");
      const header = doc.createElement("header");
      header.className = "grove-page-header";
      const footer = doc.createElement("footer");
      footer.className = "grove-page-footer";
      const focused = this.view.hasFocus();
      body.before(frame);
      frame.append(header, body, footer);
      this.page = { frame, header, footer };
      if (focused) this.view.focus();
    }

    const { frame, header, footer } = this.page;
    const left = setup.marginLeftTwips ?? 0;
    const right = setup.marginRightTwips ?? 0;
    // Scale horizontal margins with the preview width on narrow containers.
    const responsiveMargin = (margin: number) => `min(${points(margin)}, ${100 * margin / setup.widthTwips}%)`;
    frame.style.width = points(setup.widthTwips);
    frame.style.minHeight = points(setup.heightTwips);
    frame.style.paddingLeft = responsiveMargin(left);
    frame.style.paddingRight = responsiveMargin(right);
    header.style.minHeight = points(setup.marginTopTwips ?? 0);
    footer.style.minHeight = points(setup.marginBottomTwips ?? 0);
    if (header.textContent !== (setup.header ?? "")) header.textContent = setup.header ?? "";
    if (footer.textContent !== (setup.footer ?? "")) footer.textContent = setup.footer ?? "";
  }

  destroy(): void {
    this.page?.frame.remove();
    this.page = undefined;
  }
}
