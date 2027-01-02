/**
 * Common component types
 */

export interface Column {
  key: string
  label: string
  sortable?: boolean
  /** Order applied on the first click; e.g. 'desc' for times and amounts. Defaults to 'asc'. */
  sortFirstOrder?: 'asc' | 'desc'
  /**
   * Icon (an Icon name) shown before this field when it is stacked in a merged column, so fields
   * with the same format stay distinguishable. Hovering the icon shows the field label.
   */
  mergedIcon?: string
  class?: string
  formatter?: (value: any, row: any) => string
  /**
   * Merged column: several fields rendered stacked in one cell.
   * The header stays single-line; each sortable part is clickable on its own,
   * and sorting still uses the part's own key. Cells render `cell-${part.key}` slots.
   */
  parts?: Column[]
}
