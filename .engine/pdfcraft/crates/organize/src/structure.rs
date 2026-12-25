//! What a tagged document's structure tree says of pages that are deleted.
//!
//! A structure element may carry its content as text of its own: `/ActualText`, `/Alt` (a
//! picture's description), `/E` (an abbreviation written out) and `/T` (its title), ISO 32000-2
//! §14.7.2 and §14.9. Deleting a page takes its content away but not those, so a file of one
//! page kept words of the others, for anyone who looks inside it.

use std::collections::HashSet;

use pdfcraft_cos::{Dict, Document, ObjRef, Object};

use crate::OrganizeError;

/// Elements read at most; a larger tree is read this far.
const MAX_ELEMENTS: usize = 2_000_000;

struct Element {
    at: ObjRef,
    parent: Option<usize>,
    /// Something under it is on a page that stays (or can't be told).
    stays: bool,
    /// Something under it is on a deleted page.
    went: bool,
}

/// Take the texts off every structure element whose content was all on the `gone` pages. The
/// elements stay, as the tree's shape is not this operation's to change.
pub(crate) fn drop_texts_of(doc: &mut Document, gone: &[ObjRef]) -> Result<(), OrganizeError> {
    let gone: HashSet<ObjRef> = gone.iter().copied().collect();
    let Some(tree) = doc.root().and_then(|r| doc.get(r).as_dict().and_then(|c| c.get(b"StructTreeRoot").cloned())) else { return Ok(()) };
    let Some(top) = doc.resolve(&tree).as_dict().and_then(|d| d.get(b"K").cloned()) else { return Ok(()) };
    let mut found: Vec<Element> = Vec::new();
    let mut seen: HashSet<ObjRef> = HashSet::new();
    let mut open: Vec<(Object, Option<usize>)> = vec![(top, None)];
    // The page of content: its own /Pg, else its element's. Content that names none may be on any.
    let place = |d: Option<&Dict>, own: &Dict| d.and_then(|d| d.reference(b"Pg")).or_else(|| own.reference(b"Pg"));
    while let Some((kid, parent)) = open.pop() {
        let own = |found: &[Element]| parent.and_then(|p| doc.get(found[p].at).as_dict().cloned()).unwrap_or_default();
        let page = match &*doc.resolve(&kid) {
            Object::Array(kids) => {
                open.extend(kids.iter().map(|k| (k.clone(), parent)));
                continue;
            }
            Object::Int(_) => place(None, &own(&found)),
            Object::Dict(d) if d.get(b"MCID").is_some() || matches!(d.name(b"Type"), Some(b"MCR" | b"OBJR")) => place(Some(d), &own(&found)),
            Object::Dict(d) => {
                // An element written inline has no object to change: its parent keeps its texts.
                let Some(at) = kid.as_ref() else {
                    if let Some(p) = parent {
                        found[p].stays = true;
                    }
                    continue;
                };
                if seen.insert(at) && found.len() < MAX_ELEMENTS {
                    if let Some(k) = d.get(b"K") {
                        open.push((k.clone(), Some(found.len())));
                    } else if let Some(page) = d.reference(b"Pg") {
                        // Without content it is where it says it is.
                        found.push(Element { at, parent, stays: !gone.contains(&page), went: gone.contains(&page) });
                        continue;
                    }
                    found.push(Element { at, parent, stays: false, went: false });
                }
                continue;
            }
            _ => continue,
        };
        if let Some(p) = parent {
            let went = page.is_some_and(|page| gone.contains(&page));
            found[p].went |= went;
            found[p].stays |= !went;
        }
    }
    // Children come after their parents: from the last to the first each tells its own.
    for i in (0..found.len()).rev() {
        let Element { at, parent, stays, went } = found[i];
        if let Some(p) = parent {
            found[p].stays |= stays;
            found[p].went |= went;
        }
        if went && !stays {
            let texts: [&[u8]; 4] = [b"ActualText", b"Alt", b"E", b"T"];
            if doc.get(at).as_dict().is_some_and(|d| texts.iter().any(|k| d.get(k).is_some())) {
                doc.update_dict(at, |d| {
                    for k in texts {
                        d.remove(k);
                    }
                })?;
            }
        }
    }
    Ok(())
}
