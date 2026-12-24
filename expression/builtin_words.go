package expression

// builtinWords describes every non-$ name in builtin.Builtins: what it does,
// how to call it, and a short expression that proves the description true.
var builtinWords = map[string]funcInfo{
	"all": {
		Detail:    "Reports whether every element of a list satisfies a condition.",
		Signature: "all(list, predicate) bool",
		Example:   "all([2, 4, 6], {# % 2 == 0}) == true",
	},
	"none": {
		Detail:    "Reports whether no element of a list satisfies a condition.",
		Signature: "none(list, predicate) bool",
		Example:   "none([1, 3, 5], {# % 2 == 0}) == true",
	},
	"any": {
		Detail:    "Reports whether any element of a list satisfies a condition.",
		Signature: "any(list, predicate) bool",
		Example:   "any([1, 3, 5], {# % 2 == 0}) == false",
	},
	"one": {
		Detail:    "Reports whether exactly one element of a list satisfies a condition.",
		Signature: "one(list, predicate) bool",
		Example:   "one([1, 2, 3], {# % 2 == 0}) == true",
	},
	"filter": {
		Detail:    "Gives a new list of the elements that satisfy a condition.",
		Signature: "filter(list, predicate) list",
		Example:   "filter([1, 2, 3, 4], {# % 2 == 0}) == [2, 4]",
	},
	"map": {
		Detail:    "Gives a new list by applying an expression to every element.",
		Signature: "map(list, predicate) list",
		Example:   "map([1, 2, 3], {# * 2}) == [2, 4, 6]",
	},
	"find": {
		Detail:    "Finds the first element of a list that satisfies a condition.",
		Signature: "find(list, predicate) any",
		Example:   "find([1, 2, 3, 4], {# > 2}) == 3",
	},
	"findIndex": {
		Detail:    "Finds the index of the first element of a list that satisfies a condition.",
		Signature: "findIndex(list, predicate) number",
		Example:   "findIndex([1, 2, 3, 4], {# > 2}) == 2",
	},
	"findLast": {
		Detail:    "Finds the last element of a list that satisfies a condition.",
		Signature: "findLast(list, predicate) any",
		Example:   "findLast([1, 2, 3, 4], {# > 2}) == 4",
	},
	"findLastIndex": {
		Detail:    "Finds the index of the last element of a list that satisfies a condition.",
		Signature: "findLastIndex(list, predicate) number",
		Example:   "findLastIndex([1, 2, 3, 4], {# > 2}) == 3",
	},
	"count": {
		Detail:    "Counts the elements of a list that satisfy a condition. With no condition, counts the true elements.",
		Signature: "count(list, predicate) number",
		Example:   "count([1, 2, 3, 4], {# > 2}) == 2",
	},
	"groupBy": {
		Detail:    "Groups the elements of a list by the result of an expression.",
		Signature: "groupBy(list, predicate) dict",
		Example:   "groupBy([1, 2, 3, 4], {# % 2})[0] == [2, 4]",
	},
	"sortBy": {
		Detail:    "Sorts a list by the result of an expression. An optional order is asc or desc.",
		Signature: "sortBy(list, predicate, order text) list",
		Example:   "sortBy([3, 1, 4], {#}) == [1, 3, 4]",
	},
	"reduce": {
		Detail:    "Reduces a list to one value, carrying an accumulator (#acc) through each element. The accumulator starts as the first element unless you give an initial value.",
		Signature: "reduce(list, predicate, initial) any",
		Example:   "reduce([1, 2, 3], {#acc + #}, 0) == 6",
	},
	"len": {
		Detail:    "Gives the length of a list, dict or piece of text.",
		Signature: "len(value) number",
		Example:   "len('Hello') == 5",
	},
	"type": {
		Detail:    "Names the type of a value: nil, bool, int, uint, float, string, array or map.",
		Signature: "type(value) text",
		Example:   "type(42) == 'int'",
	},
	"abs": {
		Detail:    "Gives the absolute value of a number.",
		Signature: "abs(number) number",
		Example:   "abs(-5) == 5",
	},
	"ceil": {
		Detail:    "Rounds a number up to the nearest whole number.",
		Signature: "ceil(number) number",
		Example:   "ceil(1.5) == 2.0",
	},
	"floor": {
		Detail:    "Rounds a number down to the nearest whole number.",
		Signature: "floor(number) number",
		Example:   "floor(1.5) == 1.0",
	},
	"round": {
		Detail:    "Rounds a number to the nearest whole number.",
		Signature: "round(number) number",
		Example:   "round(1.5) == 2.0",
	},
	"int": {
		Detail:    "Turns a number or text into a whole number.",
		Signature: "int(value) number",
		Example:   "int('123') == 123",
	},
	"float": {
		Detail:    "Turns a number or text into a number with decimals.",
		Signature: "float(value) number",
		Example:   "float('123.45') == 123.45",
	},
	"string": {
		Detail:    "Turns a value into text.",
		Signature: "string(value) text",
		Example:   "string(123) == '123'",
	},
	"trim": {
		Detail:    "Removes whitespace, or a given set of characters, from both ends of text.",
		Signature: "trim(text, chars text) text",
		Example:   "trim('  Hello  ') == 'Hello'",
	},
	"trimPrefix": {
		Detail:    "Removes a prefix from text, if it has one.",
		Signature: "trimPrefix(text, prefix text) text",
		Example:   "trimPrefix('HelloWorld', 'Hello') == 'World'",
	},
	"trimSuffix": {
		Detail:    "Removes a suffix from text, if it has one.",
		Signature: "trimSuffix(text, suffix text) text",
		Example:   "trimSuffix('HelloWorld', 'World') == 'Hello'",
	},
	"upper": {
		Detail:    "Turns text to upper case.",
		Signature: "upper(text) text",
		Example:   "upper('hello') == 'HELLO'",
	},
	"lower": {
		Detail:    "Turns text to lower case.",
		Signature: "lower(text) text",
		Example:   "lower('HELLO') == 'hello'",
	},
	"split": {
		Detail:    "Splits text at every occurrence of a separator, up to an optional limit.",
		Signature: "split(text, sep text, limit number) list",
		Example:   "split('apple,orange,grape', ',') == ['apple', 'orange', 'grape']",
	},
	"splitAfter": {
		Detail:    "Splits text after every occurrence of a separator, keeping the separator on each piece.",
		Signature: "splitAfter(text, sep text, limit number) list",
		Example:   "splitAfter('apple,orange,grape', ',') == ['apple,', 'orange,', 'grape']",
	},
	"replace": {
		Detail:    "Replaces every occurrence of one piece of text with another.",
		Signature: "replace(text, old text, new text) text",
		Example:   "replace('Hello World', 'World', 'Universe') == 'Hello Universe'",
	},
	"repeat": {
		Detail:    "Repeats text a number of times.",
		Signature: "repeat(text, n number) text",
		Example:   "repeat('ab', 3) == 'ababab'",
	},
	"join": {
		Detail:    "Joins a list of text into one piece of text, with an optional separator.",
		Signature: "join(list, sep text) text",
		Example:   "join(['apple', 'orange', 'grape'], ',') == 'apple,orange,grape'",
	},
	"indexOf": {
		Detail:    "Gives the position of the first occurrence of a substring, or -1 if it isn't found.",
		Signature: "indexOf(text, substr text) number",
		Example:   "indexOf('apple pie', 'pie') == 6",
	},
	"lastIndexOf": {
		Detail:    "Gives the position of the last occurrence of a substring, or -1 if it isn't found.",
		Signature: "lastIndexOf(text, substr text) number",
		Example:   "lastIndexOf('apple pie apple', 'apple') == 10",
	},
	"hasPrefix": {
		Detail:    "Reports whether text starts with a prefix.",
		Signature: "hasPrefix(text, prefix text) bool",
		Example:   "hasPrefix('HelloWorld', 'Hello') == true",
	},
	"hasSuffix": {
		Detail:    "Reports whether text ends with a suffix.",
		Signature: "hasSuffix(text, suffix text) bool",
		Example:   "hasSuffix('HelloWorld', 'World') == true",
	},
	"max": {
		Detail:    "Gives the largest of the numbers given.",
		Signature: "max(number, ...numbers) number",
		Example:   "max(5, 7) == 7",
	},
	"min": {
		Detail:    "Gives the smallest of the numbers given.",
		Signature: "min(number, ...numbers) number",
		Example:   "min(5, 7) == 5",
	},
	"log2": {
		Detail:    "Gives the base-2 logarithm of a number.",
		Signature: "log2(number) number",
		Example:   "log2(8) == 3.0",
	},
	"merge": {
		Detail:    "Combines maps into one. When two maps share a key, the later one wins.",
		Signature: "merge(map, ...maps) map",
		Example:   "merge({'a': 1}, {'b': 2}).b == 2",
	},
	"mean": {
		Detail:    "Gives the average of the numbers in a list.",
		Signature: "mean(list) number",
		Example:   "mean([1, 2, 3]) == 2.0",
	},
	"median": {
		Detail:    "Gives the median of the numbers in a list.",
		Signature: "median(list) number",
		Example:   "median([1, 2, 3]) == 2.0",
	},
	"toJSON": {
		Detail:    "Turns a value into indented JSON text.",
		Signature: "toJSON(value) text",
		Example:   "{'name': 'John'} == fromJSON(toJSON({'name': 'John'}))",
	},
	"fromJSON": {
		Detail:    "Reads JSON text into a value.",
		Signature: "fromJSON(text) any",
		Example:   "fromJSON('{\"name\": \"John\", \"age\": 30}')['name'] == 'John'",
	},
	"toBase64": {
		Detail:    "Encodes text as base64.",
		Signature: "toBase64(text) text",
		Example:   "toBase64('Hello World') == 'SGVsbG8gV29ybGQ='",
	},
	"fromBase64": {
		Detail:    "Decodes base64 text.",
		Signature: "fromBase64(text) text",
		Example:   "fromBase64('SGVsbG8gV29ybGQ=') == 'Hello World'",
	},
	"now": {
		Detail:    "Gives the current date and time.",
		Signature: "now() time",
		Example:   "now().Year() > 2000",
	},
	"duration": {
		Detail:    "Parses text like 1h or 30m into a duration.",
		Signature: "duration(text) duration",
		Example:   "duration('1h').Seconds() == 3600",
	},
	"date": {
		Detail:    "Parses text into a date. An optional layout and time zone say how to read it.",
		Signature: "date(text, layout text, zone text) time",
		Example:   "date('2023-08-14').Year() == 2023",
	},
	"timezone": {
		Detail:    "Looks up a named time zone, for use with dates.",
		Signature: "timezone(name text) timezone",
		Example:   "timezone('UTC') != nil",
	},
	"first": {
		Detail:    "Gives the first element of a list.",
		Signature: "first(list) any",
		Example:   "first([1, 2, 3]) == 1",
	},
	"last": {
		Detail:    "Gives the last element of a list.",
		Signature: "last(list) any",
		Example:   "last([1, 2, 3]) == 3",
	},
	"get": {
		Detail:    "Reads an element or key from a list or dict, or nil if it isn't there.",
		Signature: "get(value, index) any",
		Example:   "get([1, 2, 3], 1) == 2",
	},
	"take": {
		Detail:    "Gives the first n elements of a list.",
		Signature: "take(list, n number) list",
		Example:   "take([1, 2, 3, 4], 2) == [1, 2]",
	},
	"keys": {
		Detail:    "Lists the keys of a dict.",
		Signature: "keys(dict) list",
		Example:   "len(keys({'name': 'John', 'age': 30})) == 2",
	},
	"values": {
		Detail:    "Lists the values of a dict.",
		Signature: "values(dict) list",
		Example:   "len(values({'name': 'John', 'age': 30})) == 2",
	},
	"toPairs": {
		Detail:    "Turns a dict into a list of [key, value] pairs.",
		Signature: "toPairs(dict) list",
		Example:   "toPairs({'name': 'John'})[0][0] == 'name' && toPairs({'name': 'John'})[0][1] == 'John'",
	},
	"fromPairs": {
		Detail:    "Turns a list of [key, value] pairs into a dict.",
		Signature: "fromPairs(list) dict",
		Example:   "fromPairs([['name', 'John']])['name'] == 'John'",
	},
	"reverse": {
		Detail:    "Reverses the order of a list.",
		Signature: "reverse(list) list",
		Example:   "reverse([3, 1, 4]) == [4, 1, 3]",
	},
	"uniq": {
		Detail:    "Drops repeated values out of a list.",
		Signature: "uniq(list) list",
		Example:   "uniq([1, 2, 3, 2, 1]) == [1, 2, 3]",
	},
	"concat": {
		Detail:    "Joins two or more lists end to end.",
		Signature: "concat(list, ...lists) list",
		Example:   "concat([1, 2], [3, 4]) == [1, 2, 3, 4]",
	},
	"flatten": {
		Detail:    "Flattens a nested list into one dimension.",
		Signature: "flatten(list) list",
		Example:   "flatten([1, 2, [3, 4]]) == [1, 2, 3, 4]",
	},
	"sort": {
		Detail:    "Sorts a list. An optional order is asc or desc.",
		Signature: "sort(list, order text) list",
		Example:   "sort([3, 1, 4]) == [1, 3, 4]",
	},
	"bitand": {
		Detail:    "Bitwise AND of two whole numbers.",
		Signature: "bitand(a number, b number) number",
		Example:   "bitand(0b1010, 0b1100) == 0b1000",
	},
	"bitor": {
		Detail:    "Bitwise OR of two whole numbers.",
		Signature: "bitor(a number, b number) number",
		Example:   "bitor(0b1010, 0b1100) == 0b1110",
	},
	"bitxor": {
		Detail:    "Bitwise XOR of two whole numbers.",
		Signature: "bitxor(a number, b number) number",
		Example:   "bitxor(0b1010, 0b1100) == 0b110",
	},
	"bitnand": {
		Detail:    "Bitwise AND NOT of two whole numbers: bits set in a and not in b.",
		Signature: "bitnand(a number, b number) number",
		Example:   "bitnand(0b1010, 0b1100) == 0b10",
	},
	"bitnot": {
		Detail:    "Bitwise NOT of a whole number.",
		Signature: "bitnot(number) number",
		Example:   "bitnot(0b1010) == -0b1011",
	},
	"bitshl": {
		Detail:    "Shifts a whole number's bits left.",
		Signature: "bitshl(number, places number) number",
		Example:   "bitshl(0b101101, 2) == 0b10110100",
	},
	"bitshr": {
		Detail:    "Shifts a whole number's bits right, keeping the sign.",
		Signature: "bitshr(number, places number) number",
		Example:   "bitshr(0b101101, 2) == 0b1011",
	},
	"bitushr": {
		Detail:    "Shifts a whole number's bits right, filling with zeros regardless of sign.",
		Signature: "bitushr(number, places number) number",
		Example:   "bitushr(4, 1) == 2",
	},
	"sum": {
		Detail:    "Adds up the numbers in a list.",
		Signature: "sum(list) number",
		Example:   "sum([1, 2, 3]) == 6",
	},
}
