// Duplicates: records of one library that are the same paper (the same
// DOI or PMID, or the same title, year and first author), set by set.
// Each record opens; the extra copies can be moved to the trash.
import { useEffect, useMemo, useState } from 'react'
import { navigate } from '../../lib/router'
import { NavToggle } from '../../ui/layout'
import { Badge, Button, Empty, ErrorText, Loading, toast } from '../../ui/ui'
import { placePath } from './ReferencesScreen'
import { rapi, type DuplicateGroup, type Row } from './rapi'

const why: Record<string, string> = { doi: 'Same DOI', pmid: 'Same PMID', title: 'Same title, year and author' }

export function Duplicates({ lib, name, canDelete, onChanged }: { lib: number; name: string; canDelete: boolean; onChanged: () => void }) {
  const [groups, setGroups] = useState<DuplicateGroup[] | null>(null)
  const [rows, setRows] = useState<Row[]>([])
  const [error, setError] = useState<unknown>(null)
  const [version, setVersion] = useState(0)
  useEffect(() => {
    Promise.all([rapi.duplicates(lib), rapi.items(lib)]).then(([g, r]) => { setGroups(g); setRows(r) }, setError)
  }, [lib, version])
  const byID = useMemo(() => new Map(rows.map((r) => [r.id, r])), [rows])

  const trashOthers = async (g: DuplicateGroup, keep: number) => {
    const others = g.ids.filter((id) => id !== keep)
    await rapi.trash(lib, others)
    toast(others.length === 1 ? 'The copy was moved to the trash' : `${others.length} copies were moved to the trash`,
      { label: 'Undo', run: async () => { await rapi.restore(lib, others); setVersion((v) => v + 1); onChanged() } })
    setVersion((v) => v + 1)
    onChanged()
  }

  return (
    <div className="ref-page">
      <div className="ref-head">
        <NavToggle />
        <h1 className="ref-title">Duplicates in {name}</h1>
      </div>
      <ErrorText error={error} />
      {groups === null ? <Loading /> : groups.length === 0 ? <Empty icon="checkSquare" text="No duplicates found" /> : (
        <ul className="ref-dupes">
          {groups.map((g) => (
            <li key={g.ids.join('-')} className="ref-dupe">
              <Badge tone="accent">{why[g.reason] ?? g.reason}</Badge>
              <ul>
                {g.ids.map((id) => {
                  const r = byID.get(id)
                  return (
                    <li key={id} className="ref-dupe-row">
                      <button type="button" className="ref-row-main" onClick={() => navigate(placePath({ lib, record: id }))}>
                        <span className="ref-row-title">{r?.title || '(no title)'}</span>
                        <span className="ref-row-sub">{r ? [r.authors, r.container, r.year || '', 'added ' + new Date(r.added).toLocaleDateString()].filter(Boolean).join(' · ') : ''}</span>
                      </button>
                      {canDelete && <Button kind="ghost" onClick={() => void trashOthers(g, id)}>Keep this one</Button>}
                    </li>
                  )
                })}
              </ul>
            </li>
          ))}
        </ul>
      )}
    </div>
  )
}
