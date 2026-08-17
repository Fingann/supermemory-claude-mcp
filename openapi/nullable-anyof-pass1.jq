# OpenAPI 3.1 -> 3.0 fixup, stage 3a of the conversion pipeline (see Makefile).
#
# The 3.1 spec expresses optionality as `anyOf: [X, {"type":"null"}]` (~108
# sites). openapi-down-convert only rewrites `type: ["x","null"]` arrays, so
# these survive and oapi-codegen fails with "unhandled Schema type: &[null]".
# This pass collapses the null member into `nullable: true` on the parent,
# inlining the sole remaining member when only one is left, and rewrites any
# bare `{"type":"null"}` schema to `{"nullable":true}`.
def isnull_schema: type=="object" and .type=="null";
walk(
  if type=="object" and (.anyOf|type)=="array" and ([.anyOf[] | select(isnull_schema)] | length) > 0 then
    ([.anyOf[] | select(isnull_schema|not)]) as $rest
    | del(.anyOf)
    | if ($rest|length)==1 then . + $rest[0] + {nullable:true}
      elif ($rest|length)==0 then . + {nullable:true}
      else . + {anyOf:$rest, nullable:true}
      end
  elif type=="object" and .type=="null" then (del(.type) + {nullable:true})
  else . end
)
