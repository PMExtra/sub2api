import type { Column } from '@/components/common/types'

export interface MergedColumnLayout {
  /** Final table columns; merged fields are folded into `parts` of their host column. */
  columns: Column[]
  /**
   * For each visible field that can be merged right now: the field it would join, i.e. the
   * nearest visible earlier field of the same merge group (hidden fields in between are skipped).
   */
  mergeTargets: Record<string, string>
}

/**
 * Folds visible columns into merged columns.
 *
 * A field marked as merged joins the column on its left when that column ends with a field of the
 * same merge group. Groups are contiguous in column order, so that field is always the nearest
 * visible earlier member: in group A-B-C with B hidden, a merged C joins A.
 */
export function buildMergedColumnLayout(
  visibleColumns: Column[],
  mergedKeys: ReadonlySet<string>,
  groupOf: Readonly<Record<string, number>>
): MergedColumnLayout {
  const columns: Column[] = []
  const mergeTargets: Record<string, string> = {}

  for (const column of visibleColumns) {
    const group = groupOf[column.key]
    const last = columns[columns.length - 1]
    const lastParts = last ? last.parts ?? [last] : []
    const lastKey = lastParts[lastParts.length - 1]?.key

    if (group != null && lastKey != null && groupOf[lastKey] === group) {
      mergeTargets[column.key] = lastKey
      if (mergedKeys.has(column.key)) {
        const parts = [...lastParts, column]
        columns[columns.length - 1] = {
          key: parts.map(part => part.key).join('+'),
          label: parts.map(part => part.label).join(' · '),
          sortable: false,
          parts
        }
        continue
      }
    }
    columns.push(column)
  }

  return { columns, mergeTargets }
}
