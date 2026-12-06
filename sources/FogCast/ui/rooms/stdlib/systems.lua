-- Installed playable systems, from each core's saved catalog entry
-- (room.core_presentations, in catalog order). Package manifests remain the
-- authority for admission, media size and launch support; these labels guide
-- navigation. model is the short name Home lists under a family. drive names
-- the disk drive and facts are the fixed things the core screen lists; both
-- are display text only. shelf says the core screen offers "Your disks".
-- A core without a catalog presentation is not listed here; Home shows it
-- through kit.cores instead, and row/family below stand in for it.
--
-- Families organize the workbench: a family is the catalog family_id and
-- family_label. Each variant retains its real core ID; this never changes
-- package, media or expansion compatibility.
--
-- Held-back cores are left out unless the launcher shows all
-- cores (room.core_shown).
local shown, by_id, ids, families, family_by_core, by_family = {}, {}, {}, {}, {}, {}
for _, row in ipairs(room.core_presentations()) do
  if room.core_shown(row.id) then
    shown[#shown+1] = row
    by_id[row.id] = row
    ids[#ids+1] = row.id
    local group_id = row.family_id or row.id
    local family = by_family[group_id]
    if not family then
      family = {id=group_id, label=row.family_label or row.label, variants={}}
      families[#families+1] = family
      by_family[group_id] = family
    end
    family.variants[#family.variants+1] = row
    family_by_core[row.id] = family
  end
end
-- row and family never fail: a core with no catalog presentation (sideloaded,
-- or a kit with no catalog store) gets a bare row named by room.core_name and
-- a family of its own.
local function row(id)
  local found = by_id[id]
  if found then return found end
  local name = room.core_name(id)
  return {id=id, label=name, mark=name, model=name}
end
local function family(id)
  local found = family_by_core[id]
  if found then return found end
  local bare = row(id)
  return {id=id, label=bare.label, variants={bare}}
end
return {rows=shown, by_id=by_id, ids=ids, families=families, family_by_core=family_by_core, row=row, family=family}
