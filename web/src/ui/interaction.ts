import {useEffect} from "react";

const EDITABLE = "input, textarea, [contenteditable=\"true\"]";

/** The text of a code editor, whose menu holds what the browser's menu would. Its search fields are ordinary fields. */
const CODE = "[data-code-pane] .cm-scroller";

const NATIVE = `${EDITABLE}, img, video, [data-native-menu]`;

function findElement(target: EventTarget | null): Element | null {
    if (target instanceof Element) {
        return target;
    }

    return target instanceof Node ? target.parentElement : null;
}

/** Whether the pointer is on something for which the browser's own menu is the useful one, even inside a resource. */
export function prefersNative(event: MouseEvent): boolean {
    const element: Element | null = findElement(event.target);

    // The context menu key reports no button, and Shift+F10 must still open the application's menu.
    if (element === null || (event.shiftKey && event.button === 2)) {
        return true;
    }

    if (element.closest(CODE) !== null) {
        // On a touch screen, holding selects text, and the system shows its own commands beside it.
        return "pointerType" in event && event.pointerType === "touch";
    }

    if (element.closest(NATIVE) !== null) {
        return true;
    }

    const link: Element | null = element.closest("a[href]");

    if (link !== null) {
        return !link.hasAttribute("data-resource");
    }

    const selection: Selection | null = getSelection();

    return selection !== null
        && !selection.isCollapsed
        && selection.toString().trim() !== ""
        && selection.containsNode(element, true);
}

/** Whether the element itself holds text that can be selected, as opposed to space around it. */
function holdsText(element: Element): boolean {
    const written: boolean = [...element.childNodes]
        .some(node => node.nodeType === Node.TEXT_NODE && (node.textContent ?? "").trim() !== "");

    return written && getComputedStyle(element).userSelect !== "none";
}

function guardMenu(event: MouseEvent): void {
    const element: Element | null = findElement(event.target);

    if (event.defaultPrevented || element === null || prefersNative(event) || holdsText(element)) {
        return;
    }

    event.preventDefault();
}

function guardDrag(event: DragEvent): void {
    const element: Element | null = findElement(event.target);

    if (element?.closest(`[draggable="true"], ${EDITABLE}`) !== null) {
        return;
    }

    event.preventDefault();
}

/**
 * Removes the browser behaviour that makes an application feel like a document: dragging text, links, and images by
 * accident, and a generic menu over empty space. Everything useful stays, as `+docs/interface-design.md` describes.
 */
export function useInteractionGuard(): void {
    useEffect(() => {
        document.addEventListener("contextmenu", guardMenu);
        document.addEventListener("dragstart", guardDrag);

        return () => {
            document.removeEventListener("contextmenu", guardMenu);
            document.removeEventListener("dragstart", guardDrag);
        };
    }, []);
}
