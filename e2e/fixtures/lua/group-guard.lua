-- Страж группы (демо прототипа Lua, invented test world).
-- Панель здоровья группы, автолечение танка, счётчик убитых.

local cfg = { tank = "Ворлак", heal_at = 0.35, heal = "колдовать исцеление %s" }

local party = state{ members = {}, order = {} }          -- временное
local fight = state{ round = 0, foe = "—", foe_level = "good",
                     heals = 0, healing = nil, events = {} }
local kills = store("убитые")                            -- хранимое

local function event(text)
  table.insert(fight.events, 1, text)
  if #fight.events > 5 then table.remove(fight.events) end
end

local function heal(name)
  send(cfg.heal:format(name))
  fight.healing = name
  fight.heals = fight.heals + 1
end

-- «Отряд: Ворлак 380/400, Эйса 200/220, ...» — одна строка на всех.
createTrigger("^Отряд: %1", function(v)
  for name, hp, max in v[1]:gmatch("([^%s,]+) (%d+)/(%d+)") do
    if not party.members[name] then table.insert(party.order, name) end
    party.members[name] = { hp = tonumber(hp), max = tonumber(max) }
  end
end)

-- Приглашение с состоянием врага: «<412ж 96м> [враг: изранен]»
createTrigger("/^<\\d+ж \\d+м> \\[(.+): (.+)\\]$/", function(v)
  fight.round = fight.round + 1
  fight.foe = v[1] .. ": " .. v[2]
  local s = v[2]
  fight.foe_level = (s == "при смерти" or s == "ужасно") and "good"
                 or (s == "изранен") and "warn" or "bad"
end)

createTrigger("^Твоё исцеление касается: %1 (+%2).", function(v)
  if fight.healing == v[1] then fight.healing = nil end
  event("+" .. v[2] .. " " .. v[1])
end)

createTrigger("^%1 повержен!", function(v)
  kills[v[1]] = (kills[v[1]] or 0) + 1
  fight.foe, fight.foe_level = "—", "good"
  event(v[1] .. " повержен")
end)

-- Макрос: танк ниже 35 % — лечим сами, один раз на каждое падение.
watch(function()
  local t = party.members[cfg.tank]
  return t ~= nil and t.hp / t.max < cfg.heal_at
end, function(low)
  if low and not fight.healing then
    local t = party.members[cfg.tank]
    heal(cfg.tank)
    echo(("\27[1;33m[lua] %s: %d%% — колдую исцеление\27[0m"):format(cfg.tank, math.floor(t.hp * 100 / t.max)))
    event("макрос: исцеление " .. cfg.tank)
  end
end)

panel("Группа", function()
  local rows = {}
  for _, name in ipairs(party.order) do
    local m = party.members[name]
    rows[#rows + 1] = {
      name == cfg.tank and badge(name .. " · танк", "info") or name,
      bar(m.hp, m.max),
      fight.healing == name and badge("лечу…", "warn") or "",
      button("лечить", cfg.heal:format(name), m.hp / m.max < 0.5 and "bad" or nil),
    }
  end
  return grid{ columns = { "Имя", "Здоровье", "", "" }, rows = rows }
end)

panel("Бой", function()
  local total = 0
  for _, n in pairs(kills) do total = total + n end
  local log = {}
  for i, e in ipairs(fight.events) do log[i] = e end
  return {
    flex{
      stat(fight.round, "раунд"),
      stat(fight.foe, "враг", fight.foe_level),
      stat(fight.heals, "исцелений", "warn"),
      stat(total, "убито", "good"),
    },
    lines(#log > 0 and log or { "событий нет" }),
  }
end)
