/**
 * Common component types
 */

export interface Column {
  key: string
  label: string
  sortable?: boolean
  class?: string
  formatter?: (value: any, row: any) => string
  /**
   * Merged column: several fields rendered stacked in one cell.
   * The header stays single-line; each sortable part is clickable on its own,
   * and sorting still uses the part's own key. Cells render `cell-${part.key}` slots.
   */
  parts?: Column[]
}
