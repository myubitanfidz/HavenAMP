export interface DialogPointerCoords {
  clientX: number;
  clientY: number;
}

export interface DialogRectTarget {
  getBoundingClientRect(): {
    left: number;
    right: number;
    top: number;
    bottom: number;
  };
}

/** Returns true when pointer coordinates fall outside the dialog's bounding rectangle. */
export function isOutsideDialog(
  event: DialogPointerCoords,
  dialog: DialogRectTarget
): boolean {
  const rect = dialog.getBoundingClientRect();
  return (
    event.clientX < rect.left ||
    event.clientX > rect.right ||
    event.clientY < rect.top ||
    event.clientY > rect.bottom
  );
}
