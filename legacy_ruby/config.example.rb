# Sample config

class Config
  extend Configurable

  # Hotkeys section, hotkey format there https://github.com/jaywcjlove/hotkeys-js
  key 'f4', 'взя тру;взя все тру;брос тру'
  key 'pageup', 'север'
  key 'pagedown', 'юг'
  key 'end', 'восток'
  key 'home', 'запад'

  # Variables section, use them with $var in any commands
  var 'котомка', 'котом'

  # Aliases section.
  #
  # @param alias_name [String] The alias or shortcut that triggers the corresponding command.
  #   This is typically a shortened version of the full command that you want to map to a longer action.
  #   Example: `'тт'` will trigger the command `'тык %1;финт'`.
  #
  # @param command [String] The full command that will be triggered when the alias is used.
  #   It may include placeholders like `%1`, `%2`, etc., which are replaced with the arguments passed to the alias.
  #   Example: `'тык %1;финт'` will use the value of `%1` (the argument) in place of the placeholder.
  #
  # @example
  #   aliass 'тт', 'тык %1;финт'
  #   # Triggers the command "тык [argument];финт" when the alias "тт" is used.
  #   # The argument will replace the "%1" placeholder in the command.
  #
  #   aliass 'прятк', 'сня %1;пол %1 $котомка'
  #   # Triggers the command "сня [argument];пол [argument] $котомка" when the alias "прятк" is used.
  #   # The argument will replace "%1" in both parts of the command.
  #
  #   aliass 'достань', 'взя %1 $котомка;наде %1'
  #   # Triggers the command "взя [argument] $котомка;наде [argument]" when the alias "достань" is used.
  #   # The argument will replace "%1" in both parts of the command.
  aliass 'тт', 'тык %1;финт'
  aliass 'прятк', 'сня %1;пол %1 $котомка'
  aliass 'достань', 'взя %1 $котомка;наде %1'

  # Triggers section.
  #
  # @param regexp [Regexp] The regular expression pattern that should be matched in the game message.
  #   If the pattern matches part of a message, the corresponding action will be triggered.
  #   Example: /^(Жмыхорка) прошлепала/ matches messages starting with "Жмыхорка прошлепала".
  #
  # @param response [String] The response string to be sent or logged when the pattern matches.
  #   It can include capture groups from the regular expression (e.g., %1) which will be replaced
  #   by the corresponding matched parts from the message. Example: 'привет %1' sends a greeting
  #   with the captured group from the pattern.
  #
  # @param button [Boolean] (optional) If set to true, the action will include a button in the UI
  #   that can be pressed to trigger the action. This is useful for situational triggers where you
  #   need to decide before performing the action. When `button` is false, the command runs immediately.
  #   Example: If `button` is true, a button appears, and to activate the command, you need to press the button.
  #
  # @param transform [Proc] (optional) A lambda or proc that is applied to the captured value
  #   before it is used in the action. This is useful for modifying or formatting the matched string.
  #   Example: `-> { _1.to_s[0..-2] }` removes the last character from the matched string.
  act(/^(Жмыхорка) прошлепала/, 'привет %1')
  act(/^Сонный (сыч) моргает на коряге./, 'привет %1', button: true)
  act(/^Вы подсекли (.+) черенком, сбивая \S+ с ног!$/, 'пнуть %1', button: true, transform: -> { _1.to_s[0..-2] })
  act(/R.I.P.$/, 'взя все *.тру', button: true)
  act(/R.I.P.$/, 'взя моне *.тру', button: true)
  act(/^Чумазый жмыхарь бредет вдоль кочек./, 'тык жмыхар', button: true)
end
