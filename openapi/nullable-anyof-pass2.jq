# OpenAPI 3.1 -> 3.0 fixup, stage 3b of the conversion pipeline (see Makefile).
#
# jq's walk() is bottom-up: by the time pass 1 inspects a parent's anyOf, a
# nested `{"type":"null"}` member has already been rewritten to
# `{"nullable":true}` and no longer matches pass 1's null-member predicate.
# This second pass matches BOTH forms and collapses the remaining anyOf sites.
def isnullish: type=="object" and ((.type=="null") or (. == {"nullable":true}));
walk(
  if type=="object" and (.anyOf|type)=="array" and ([.anyOf[] | select(isnullish)] | length) > 0 then
    ([.anyOf[] | select(isnullish|not)]) as $rest
    | del(.anyOf)
    | if ($rest|length)==1 then $rest[0] + . + {nullable:true}
      elif ($rest|length)==0 then . + {nullable:true}
      else . + {anyOf:$rest, nullable:true}
      end
  else . end
)
