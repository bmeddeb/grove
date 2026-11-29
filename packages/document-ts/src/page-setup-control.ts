import { canonicalJSON, defaultPageSetup, TWIPS_PER_INCH, type PageSetup } from "./document.js";
import type { GroveEditor } from "./editor.js";

const paperSizes = {
  letter: [12240, 15840],
  a4: [11906, 16838],
} as const;

export function createPageSetupControl(editor: GroveEditor, doc: Document) {
  const form = doc.createElement("form");
  form.className = "grove-page-setup";
  form.hidden = true;
  form.setAttribute("aria-label", "Page setup");

  const layout = doc.createElement("fieldset");
  const legend = doc.createElement("legend");
  legend.textContent = "Page setup";
  layout.append(legend);
  form.append(layout);
  const labeled = <T extends HTMLElement>(label: string, input: T): T => {
    const field = doc.createElement("label");
    field.textContent = label;
    field.append(input);
    layout.append(field);
    return input;
  };
  const select = (label: string, options: readonly (readonly [string, string])[]) => {
    const control = doc.createElement("select");
    for (const [value, title] of options) {
      const option = doc.createElement("option");
      option.value = value;
      option.textContent = title;
      control.append(option);
    }
    return labeled(label, control);
  };
  const paper = select("Paper size", [["letter", "Letter"], ["a4", "A4"], ["custom", "Current custom size"]]);
  const orientation = select("Orientation", [["portrait", "Portrait"], ["landscape", "Landscape"]]);
  const inches = (label: string) => {
    const control = doc.createElement("input");
    control.type = "number";
    control.min = "0";
    control.step = "any";
    control.required = true;
    return labeled(`${label} margin (inches)`, control);
  };
  const top = inches("Top"), right = inches("Right"), bottom = inches("Bottom"), left = inches("Left");
  const header = labeled("Header", doc.createElement("textarea"));
  const footer = labeled("Footer", doc.createElement("textarea"));
  header.rows = footer.rows = 2;
  const error = doc.createElement("p");
  error.setAttribute("role", "alert");
  error.hidden = true;
  form.append(error);

  const actions = doc.createElement("div");
  actions.className = "grove-page-setup-actions";
  const button = (title: string, type: "button" | "submit") => {
    const node = doc.createElement("button");
    node.type = type;
    node.textContent = title;
    actions.append(node);
    return node;
  };
  button("Apply", "submit");
  const reset = button("Reset page setup", "button");
  const cancel = button("Cancel", "button");
  form.append(actions);

  let trigger: HTMLButtonElement | undefined;
  let openedSetup = "null";
  let openedFields = "";
  let customSize: readonly [number, number] = paperSizes.letter;

  function close(): void {
    form.hidden = true;
    trigger?.setAttribute("aria-expanded", "false");
  }

  function toggle(): void {
    if (!form.hidden) {
      close();
      return;
    }
    const current = editor.getEnvelope().pageSetup;
    openedSetup = canonicalJSON(current);
    const setup = current ?? defaultPageSetup();
    const { widthTwips: width, heightTwips: height } = setup;
    customSize = [Math.min(width, height), Math.max(width, height)];
    const preset = Object.entries(paperSizes).find(([, size]) => size[0] === customSize[0] && size[1] === customSize[1]);
    paper.options[2].hidden = preset !== undefined;
    paper.value = preset?.[0] ?? "custom";
    orientation.value = width > height ? "landscape" : "portrait";
    top.value = String((setup.marginTopTwips ?? 0) / TWIPS_PER_INCH);
    right.value = String((setup.marginRightTwips ?? 0) / TWIPS_PER_INCH);
    bottom.value = String((setup.marginBottomTwips ?? 0) / TWIPS_PER_INCH);
    left.value = String((setup.marginLeftTwips ?? 0) / TWIPS_PER_INCH);
    header.value = setup.header ?? "";
    footer.value = setup.footer ?? "";
    openedFields = canonicalJSON(readFields());
    error.hidden = true;
    form.hidden = false;
    trigger?.setAttribute("aria-expanded", "true");
    paper.focus();
  }

  function apply(setup: PageSetup | null): void {
    try {
      const changed = setup === null ? openedSetup !== "null" : canonicalJSON(setup) !== openedFields;
      if (changed) {
        if (canonicalJSON(editor.getEnvelope().pageSetup) !== openedSetup) {
          throw new Error("Page setup changed while these controls were open. Close and reopen to see the current settings.");
        }
        editor.setPageSetup(setup);
      }
      close();
      if (editor.view) editor.view.focus();
      else trigger?.focus();
    } catch (cause) {
      error.textContent = cause instanceof Error ? cause.message : "Unable to update page setup";
      error.hidden = false;
    }
  }

  function readFields(): PageSetup {
    const [short, long] = paperSizes[paper.value as keyof typeof paperSizes] ?? customSize;
    const landscape = orientation.value === "landscape";
    const twips = (field: HTMLInputElement) => Math.round(field.valueAsNumber * TWIPS_PER_INCH);
    return {
      widthTwips: landscape ? long : short, heightTwips: landscape ? short : long,
      marginTopTwips: twips(top), marginRightTwips: twips(right),
      marginBottomTwips: twips(bottom), marginLeftTwips: twips(left),
      header: header.value, footer: footer.value,
    };
  }

  form.addEventListener("submit", (event) => {
    event.preventDefault();
    event.stopPropagation();
    apply(readFields());
  });
  reset.addEventListener("click", () => apply(null));
  const dismiss = () => { close(); trigger?.focus(); };
  cancel.addEventListener("click", dismiss);
  form.addEventListener("keydown", (event) => {
    if (event.key === "Escape") {
      event.preventDefault();
      event.stopPropagation();
      dismiss();
    }
  });

  return {
    form, toggle,
    bind(button: HTMLButtonElement) {
      trigger = button;
      trigger.setAttribute("aria-expanded", "false");
    },
  };
}
