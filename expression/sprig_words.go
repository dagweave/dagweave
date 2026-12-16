package expression

// sprigWords describes every name in sprigFuncs: what it does, how to call
// it, and a short expression that proves the description true. Keyed by the
// bare Sprig name, without the "sprig." prefix Words() adds.
var sprigWords = map[string]funcInfo{
	// Strings
	"hello": {
		Detail:    "Returns a fixed greeting. Mostly used to check Sprig is wired up.",
		Signature: "sprig.hello() text",
		Example:   "sprig.hello() == 'Hello!'",
	},
	"abbrev": {
		Detail:    "Shortens text to a width, ending in ... if it was cut.",
		Signature: "sprig.abbrev(width number, text) text",
		Example:   "sprig.abbrev(7, 'abcdefghij') == 'abcd...'",
	},
	"abbrevboth": {
		Detail:    "Shortens text from both ends, keeping a middle window.",
		Signature: "sprig.abbrevboth(left number, right number, text) text",
		Example:   "len(sprig.abbrevboth(5, 10, 'abcdefghijklmnopqrstuvwxyz')) <= 10",
	},
	"trunc": {
		Detail:    "Cuts text to a length. A negative length keeps that many characters from the end.",
		Signature: "sprig.trunc(n number, text) text",
		Example:   "sprig.trunc(3, 'hello') == 'hel'",
	},
	"trim": {
		Detail:    "Removes leading and trailing whitespace.",
		Signature: "sprig.trim(text) text",
		Example:   "sprig.trim('  hi  ') == 'hi'",
	},
	"upper": {
		Detail:    "Turns text to upper case.",
		Signature: "sprig.upper(text) text",
		Example:   "sprig.upper('abc') == 'ABC'",
	},
	"lower": {
		Detail:    "Turns text to lower case.",
		Signature: "sprig.lower(text) text",
		Example:   "sprig.lower('ABC') == 'abc'",
	},
	"title": {
		Detail:    "Capitalizes the first letter of each word.",
		Signature: "sprig.title(text) text",
		Example:   "sprig.title('hello world') == 'Hello World'",
	},
	"untitle": {
		Detail:    "Lowercases the first letter of text.",
		Signature: "sprig.untitle(text) text",
		Example:   "sprig.untitle('Hello') == 'hello'",
	},
	"substr": {
		Detail:    "Takes a slice of text between two positions.",
		Signature: "sprig.substr(start number, end number, text) text",
		Example:   "sprig.substr(0, 3, 'hello') == 'hel'",
	},
	"repeat": {
		Detail:    "Repeats text a number of times.",
		Signature: "sprig.repeat(count number, text) text",
		Example:   "sprig.repeat(3, 'ab') == 'ababab'",
	},
	"trimall": {
		Detail:    "Removes any of a set of characters from both ends of text. Deprecated in favor of trimAll.",
		Signature: "sprig.trimall(cutset text, text) text",
		Example:   "sprig.trimall('$', '$$hi$$') == 'hi'",
	},
	"trimAll": {
		Detail:    "Removes any of a set of characters from both ends of text.",
		Signature: "sprig.trimAll(cutset text, text) text",
		Example:   "sprig.trimAll('$', '$$hi$$') == 'hi'",
	},
	"trimSuffix": {
		Detail:    "Removes a suffix from text, if it has one.",
		Signature: "sprig.trimSuffix(suffix text, text) text",
		Example:   "sprig.trimSuffix('.txt', 'file.txt') == 'file'",
	},
	"trimPrefix": {
		Detail:    "Removes a prefix from text, if it has one.",
		Signature: "sprig.trimPrefix(prefix text, text) text",
		Example:   "sprig.trimPrefix('/root/', '/root/path') == 'path'",
	},
	"nospace": {
		Detail:    "Removes every whitespace character from text.",
		Signature: "sprig.nospace(text) text",
		Example:   "sprig.nospace('a b  c') == 'abc'",
	},
	"initials": {
		Detail:    "Takes the first letter of each word.",
		Signature: "sprig.initials(text) text",
		Example:   "sprig.initials('John Doe') == 'JD'",
	},
	"randAlphaNum": {
		Detail:    "Makes a random string of letters and digits.",
		Signature: "sprig.randAlphaNum(length number) text",
		Example:   "len(sprig.randAlphaNum(8)) == 8",
	},
	"randAlpha": {
		Detail:    "Makes a random string of letters.",
		Signature: "sprig.randAlpha(length number) text",
		Example:   "len(sprig.randAlpha(8)) == 8",
	},
	"randAscii": {
		Detail:    "Makes a random string of ASCII characters.",
		Signature: "sprig.randAscii(length number) text",
		Example:   "len(sprig.randAscii(8)) == 8",
	},
	"randNumeric": {
		Detail:    "Makes a random string of digits.",
		Signature: "sprig.randNumeric(length number) text",
		Example:   "len(sprig.randNumeric(8)) == 8",
	},
	"swapcase": {
		Detail:    "Swaps upper case letters to lower case and back.",
		Signature: "sprig.swapcase(text) text",
		Example:   "sprig.swapcase('Hello') == 'hELLO'",
	},
	"shuffle": {
		Detail:    "Puts the characters of text in a random order.",
		Signature: "sprig.shuffle(text) text",
		Example:   "len(sprig.shuffle('abcdef')) == 6",
	},
	"snakecase": {
		Detail:    "Turns CamelCase text into snake_case.",
		Signature: "sprig.snakecase(text) text",
		Example:   "sprig.snakecase('CamelCase') == 'camel_case'",
	},
	"camelcase": {
		Detail:    "Turns snake_case or kebab-case text into PascalCase.",
		Signature: "sprig.camelcase(text) text",
		Example:   "sprig.camelcase('some_var') == 'SomeVar'",
	},
	"kebabcase": {
		Detail:    "Turns CamelCase text into kebab-case.",
		Signature: "sprig.kebabcase(text) text",
		Example:   "sprig.kebabcase('CamelCase') == 'camel-case'",
	},
	"wrap": {
		Detail:    "Wraps text onto new lines so no line is longer than a width.",
		Signature: "sprig.wrap(width number, text) text",
		Example:   "sprig.contains('\\n', sprig.wrap(5, 'a b c d e')) == true",
	},
	"wrapWith": {
		Detail:    "Wraps text at a width, joining the lines with a separator you choose instead of a newline.",
		Signature: "sprig.wrapWith(width number, sep text, text) text",
		Example:   "sprig.contains('|', sprig.wrapWith(5, '|', 'a b c d e')) == true",
	},
	"contains": {
		Detail:    "Reports whether text holds a substring.",
		Signature: "sprig.contains(substr text, text) bool",
		Example:   "sprig.contains('ell', 'Hello') == true",
	},
	"hasPrefix": {
		Detail:    "Reports whether text starts with a prefix.",
		Signature: "sprig.hasPrefix(prefix text, text) bool",
		Example:   "sprig.hasPrefix('Hello', 'HelloWorld') == true",
	},
	"hasSuffix": {
		Detail:    "Reports whether text ends with a suffix.",
		Signature: "sprig.hasSuffix(suffix text, text) bool",
		Example:   "sprig.hasSuffix('World', 'HelloWorld') == true",
	},
	"quote": {
		Detail:    "Wraps each value in double quotes and joins them with a space.",
		Signature: "sprig.quote(value, ...) text",
		Example:   "sprig.quote('a', 'b') == '\"a\" \"b\"'",
	},
	"squote": {
		Detail:    "Wraps each value in single quotes and joins them with a space.",
		Signature: "sprig.squote(value, ...) text",
		Example:   `sprig.squote('a', 'b') == "'a' 'b'"`,
	},
	"cat": {
		Detail:    "Joins values with a space, skipping any that are empty.",
		Signature: "sprig.cat(value, ...) text",
		Example:   "sprig.cat('a', 'b', 'c') == 'a b c'",
	},
	"indent": {
		Detail:    "Adds spaces to the front of every line of text.",
		Signature: "sprig.indent(spaces number, text) text",
		Example:   "sprig.indent(2, 'a') == '  a'",
	},
	"nindent": {
		Detail:    "Same as indent, but with a newline in front too.",
		Signature: "sprig.nindent(spaces number, text) text",
		Example:   "sprig.nindent(2, 'a: 1') == '\\n  a: 1'",
	},
	"replace": {
		Detail:    "Replaces every occurrence of one piece of text with another.",
		Signature: "sprig.replace(old text, new text, text) text",
		Example:   "sprig.replace('l', 'L', 'hello') == 'heLLo'",
	},
	"plural": {
		Detail:    "Picks the singular or plural word for a count.",
		Signature: "sprig.plural(one text, many text, count number) text",
		Example:   "sprig.plural('apple', 'apples', 2) == 'apples'",
	},
	"sha1sum": {
		Detail:    "Hashes text with SHA-1, as hex.",
		Signature: "sprig.sha1sum(text) text",
		Example:   "len(sprig.sha1sum('abc')) == 40",
	},
	"sha256sum": {
		Detail:    "Hashes text with SHA-256, as hex.",
		Signature: "sprig.sha256sum(text) text",
		Example:   "len(sprig.sha256sum('abc')) == 64",
	},
	"sha512sum": {
		Detail:    "Hashes text with SHA-512, as hex.",
		Signature: "sprig.sha512sum(text) text",
		Example:   "len(sprig.sha512sum('abc')) == 128",
	},
	"adler32sum": {
		Detail:    "Checksums text with Adler-32, as a decimal number.",
		Signature: "sprig.adler32sum(text) text",
		Example:   "int(sprig.adler32sum('abc')) > 0",
	},
	"toString": {
		Detail:    "Turns a value into text.",
		Signature: "sprig.toString(value) text",
		Example:   "sprig.toString(42) == '42'",
	},

	// Type conversion and numbers
	"atoi": {
		Detail:    "Turns text into a whole number. Gives 0 if it isn't one.",
		Signature: "sprig.atoi(text) number",
		Example:   "sprig.atoi('42') == 42",
	},
	"int64": {
		Detail:    "Turns a value into a 64-bit whole number.",
		Signature: "sprig.int64(value) number",
		Example:   "sprig.int64('42') == 42",
	},
	"int": {
		Detail:    "Turns a value into a whole number.",
		Signature: "sprig.int(value) number",
		Example:   "sprig.int('42') == 42",
	},
	"float64": {
		Detail:    "Turns a value into a number with decimals.",
		Signature: "sprig.float64(value) number",
		Example:   "sprig.float64('4.2') == 4.2",
	},
	"toDecimal": {
		Detail:    "Reads text as a Unix-style octal number and gives it back as decimal.",
		Signature: "sprig.toDecimal(text) number",
		Example:   "sprig.toDecimal('755') == 493",
	},
	"seq": {
		Detail:    "Builds a space-separated list of numbers, like a start, step and stop.",
		Signature: "sprig.seq(...numbers) text",
		Example:   "sprig.seq(3) == '1 2 3'",
	},
	"add1": {
		Detail:    "Adds one to a number.",
		Signature: "sprig.add1(number) number",
		Example:   "sprig.add1(1) == 2",
	},
	"add": {
		Detail:    "Adds numbers together.",
		Signature: "sprig.add(...numbers) number",
		Example:   "sprig.add(1, 2, 3) == 6",
	},
	"sub": {
		Detail:    "Subtracts one number from another.",
		Signature: "sprig.sub(a number, b number) number",
		Example:   "sprig.sub(5, 2) == 3",
	},
	"div": {
		Detail:    "Divides one number by another, as whole numbers.",
		Signature: "sprig.div(a number, b number) number",
		Example:   "sprig.div(6, 2) == 3",
	},
	"mod": {
		Detail:    "Gives the remainder of dividing one number by another.",
		Signature: "sprig.mod(a number, b number) number",
		Example:   "sprig.mod(7, 3) == 1",
	},
	"mul": {
		Detail:    "Multiplies numbers together.",
		Signature: "sprig.mul(a number, ...numbers) number",
		Example:   "sprig.mul(2, 3, 4) == 24",
	},
	"randInt": {
		Detail:    "Picks a random whole number in a range, including the low end and excluding the high end.",
		Signature: "sprig.randInt(min number, max number) number",
		Example:   "sprig.randInt(5, 6) == 5",
	},
	"add1f": {
		Detail:    "Adds one to a number with decimals.",
		Signature: "sprig.add1f(number) number",
		Example:   "sprig.add1f(1.5) == 2.5",
	},
	"addf": {
		Detail:    "Adds numbers with decimals together.",
		Signature: "sprig.addf(...numbers) number",
		Example:   "sprig.addf(1.5, 2.5) == 4",
	},
	"subf": {
		Detail:    "Subtracts numbers with decimals from the first one.",
		Signature: "sprig.subf(a number, ...numbers) number",
		Example:   "sprig.subf(5.5, 2) == 3.5",
	},
	"divf": {
		Detail:    "Divides a number with decimals by the numbers after it.",
		Signature: "sprig.divf(a number, ...numbers) number",
		Example:   "sprig.divf(9, 3) == 3",
	},
	"mulf": {
		Detail:    "Multiplies numbers with decimals together.",
		Signature: "sprig.mulf(a number, ...numbers) number",
		Example:   "sprig.mulf(2.5, 4) == 10",
	},
	"biggest": {
		Detail:    "Gives the largest of the whole numbers passed in. Same as max.",
		Signature: "sprig.biggest(a number, ...numbers) number",
		Example:   "sprig.biggest(3, 7) == 7",
	},
	"max": {
		Detail:    "Gives the largest of the whole numbers passed in.",
		Signature: "sprig.max(a number, ...numbers) number",
		Example:   "sprig.max(3, 7) == 7",
	},
	"min": {
		Detail:    "Gives the smallest of the whole numbers passed in.",
		Signature: "sprig.min(a number, ...numbers) number",
		Example:   "sprig.min(3, 7) == 3",
	},
	"maxf": {
		Detail:    "Gives the largest of the numbers with decimals passed in.",
		Signature: "sprig.maxf(a number, ...numbers) number",
		Example:   "sprig.maxf(3.5, 7.1) == 7.1",
	},
	"minf": {
		Detail:    "Gives the smallest of the numbers with decimals passed in.",
		Signature: "sprig.minf(a number, ...numbers) number",
		Example:   "sprig.minf(3.5, 7.1) == 3.5",
	},
	"ceil": {
		Detail:    "Rounds a number up to the nearest whole number.",
		Signature: "sprig.ceil(number) number",
		Example:   "sprig.ceil(1.5) == 2",
	},
	"floor": {
		Detail:    "Rounds a number down to the nearest whole number.",
		Signature: "sprig.floor(number) number",
		Example:   "sprig.floor(1.5) == 1",
	},
	"round": {
		Detail:    "Rounds a number to a given number of decimal places.",
		Signature: "sprig.round(number, places number) number",
		Example:   "sprig.round(3.14159, 2) == 3.14",
	},
	"until": {
		Detail:    "Counts from 0 up to (not including) a number, as a list.",
		Signature: "sprig.until(count number) list",
		Example:   "toJson(sprig.until(3)) == '[0,1,2]'",
	},
	"untilStep": {
		Detail:    "Counts from a start up to a stop, by a step, as a list.",
		Signature: "sprig.untilStep(start number, stop number, step number) list",
		Example:   "toJson(sprig.untilStep(0, 10, 4)) == '[0,4,8]'",
	},

	// Encoding
	"b64enc": {
		Detail:    "Encodes text as base64.",
		Signature: "sprig.b64enc(text) text",
		Example:   "sprig.b64enc('hi') == 'aGk='",
	},
	"b64dec": {
		Detail:    "Decodes base64 text.",
		Signature: "sprig.b64dec(text) text",
		Example:   "sprig.b64dec('aGk=') == 'hi'",
	},
	"b32enc": {
		Detail:    "Encodes text as base32.",
		Signature: "sprig.b32enc(text) text",
		Example:   "sprig.b32dec(sprig.b32enc('hi')) == 'hi'",
	},
	"b32dec": {
		Detail:    "Decodes base32 text.",
		Signature: "sprig.b32dec(text) text",
		Example:   "sprig.b32dec(sprig.b32enc('hi')) == 'hi'",
	},

	// Lists
	"join": {
		Detail:    "Joins a list into text with a separator between each value.",
		Signature: "sprig.join(sep text, list) text",
		Example:   "sprig.join(',', [1, 2, 3]) == '1,2,3'",
	},
	"sortAlpha": {
		Detail:    "Sorts a list of text alphabetically.",
		Signature: "sprig.sortAlpha(list) list",
		Example:   "sprig.sortAlpha(['b', 'a', 'c']) == ['a', 'b', 'c']",
	},
	"split": {
		Detail:    "Splits text at a separator into a dict keyed _0, _1, and so on.",
		Signature: "sprig.split(sep text, text) dict",
		Example:   "sprig.split(',', 'a,b')['_0'] == 'a' && sprig.split(',', 'a,b')['_1'] == 'b'",
	},
	"splitList": {
		Detail:    "Splits text at a separator into a list.",
		Signature: "sprig.splitList(sep text, text) list",
		Example:   "sprig.splitList(',', 'a,b,c') == ['a', 'b', 'c']",
	},
	"splitn": {
		Detail:    "Splits text at a separator into at most n pieces, as a dict keyed _0, _1, and so on.",
		Signature: "sprig.splitn(sep text, n number, text) dict",
		Example:   "sprig.splitn(',', 2, 'a,b,c')['_0'] == 'a' && sprig.splitn(',', 2, 'a,b,c')['_1'] == 'b,c'",
	},
	"toStrings": {
		Detail:    "Turns a list of any values into a list of text.",
		Signature: "sprig.toStrings(list) list",
		Example:   "sprig.toStrings([1, 2, 3]) == ['1', '2', '3']",
	},
	"list": {
		Detail:    "Builds a list out of the values given.",
		Signature: "sprig.list(value, ...) list",
		Example:   "sprig.list(1, 2, 3) == [1, 2, 3]",
	},
	"tuple": {
		Detail:    "Builds a list out of the values given. Same as list.",
		Signature: "sprig.tuple(value, ...) list",
		Example:   "sprig.tuple(1, 2, 3) == [1, 2, 3]",
	},
	"push": {
		Detail:    "Adds a value onto the end of a list, giving a new list.",
		Signature: "sprig.push(list, value) list",
		Example:   "sprig.push([1, 2], 3) == [1, 2, 3]",
	},
	"append": {
		Detail:    "Adds a value onto the end of a list, giving a new list. Same as push.",
		Signature: "sprig.append(list, value) list",
		Example:   "sprig.append([1, 2], 3) == [1, 2, 3]",
	},
	"mustPush": {
		Detail:    "Adds a value onto the end of a list, or fails if it isn't a list.",
		Signature: "sprig.mustPush(list, value) list",
		Example:   "sprig.mustPush([1, 2], 3) == [1, 2, 3]",
	},
	"mustAppend": {
		Detail:    "Adds a value onto the end of a list, or fails if it isn't a list. Same as mustPush.",
		Signature: "sprig.mustAppend(list, value) list",
		Example:   "sprig.mustAppend([1, 2], 3) == [1, 2, 3]",
	},
	"prepend": {
		Detail:    "Adds a value onto the front of a list, giving a new list.",
		Signature: "sprig.prepend(list, value) list",
		Example:   "sprig.prepend([2, 3], 1) == [1, 2, 3]",
	},
	"mustPrepend": {
		Detail:    "Adds a value onto the front of a list, or fails if it isn't a list.",
		Signature: "sprig.mustPrepend(list, value) list",
		Example:   "sprig.mustPrepend([2, 3], 1) == [1, 2, 3]",
	},
	"first": {
		Detail:    "Gives the first item of a list.",
		Signature: "sprig.first(list) any",
		Example:   "sprig.first([1, 2, 3]) == 1",
	},
	"mustFirst": {
		Detail:    "Gives the first item of a list, or fails if it isn't a list.",
		Signature: "sprig.mustFirst(list) any",
		Example:   "sprig.mustFirst([1, 2, 3]) == 1",
	},
	"rest": {
		Detail:    "Gives every item of a list except the first.",
		Signature: "sprig.rest(list) list",
		Example:   "sprig.rest([1, 2, 3]) == [2, 3]",
	},
	"mustRest": {
		Detail:    "Gives every item of a list except the first, or fails if it isn't a list.",
		Signature: "sprig.mustRest(list) list",
		Example:   "sprig.mustRest([1, 2, 3]) == [2, 3]",
	},
	"last": {
		Detail:    "Gives the last item of a list.",
		Signature: "sprig.last(list) any",
		Example:   "sprig.last([1, 2, 3]) == 3",
	},
	"mustLast": {
		Detail:    "Gives the last item of a list, or fails if it isn't a list.",
		Signature: "sprig.mustLast(list) any",
		Example:   "sprig.mustLast([1, 2, 3]) == 3",
	},
	"initial": {
		Detail:    "Gives every item of a list except the last.",
		Signature: "sprig.initial(list) list",
		Example:   "sprig.initial([1, 2, 3]) == [1, 2]",
	},
	"mustInitial": {
		Detail:    "Gives every item of a list except the last, or fails if it isn't a list.",
		Signature: "sprig.mustInitial(list) list",
		Example:   "sprig.mustInitial([1, 2, 3]) == [1, 2]",
	},
	"reverse": {
		Detail:    "Reverses the order of a list.",
		Signature: "sprig.reverse(list) list",
		Example:   "sprig.reverse([1, 2, 3]) == [3, 2, 1]",
	},
	"mustReverse": {
		Detail:    "Reverses the order of a list, or fails if it isn't a list.",
		Signature: "sprig.mustReverse(list) list",
		Example:   "sprig.mustReverse([1, 2, 3]) == [3, 2, 1]",
	},
	"compact": {
		Detail:    "Drops the empty values out of a list.",
		Signature: "sprig.compact(list) list",
		Example:   "sprig.compact(['a', '', 'b']) == ['a', 'b']",
	},
	"mustCompact": {
		Detail:    "Drops the empty values out of a list, or fails if it isn't a list.",
		Signature: "sprig.mustCompact(list) list",
		Example:   "sprig.mustCompact(['a', '', 'b']) == ['a', 'b']",
	},
	"uniq": {
		Detail:    "Drops repeated values out of a list.",
		Signature: "sprig.uniq(list) list",
		Example:   "sprig.uniq([1, 2, 2, 3]) == [1, 2, 3]",
	},
	"mustUniq": {
		Detail:    "Drops repeated values out of a list, or fails if it isn't a list.",
		Signature: "sprig.mustUniq(list) list",
		Example:   "sprig.mustUniq([1, 2, 2, 3]) == [1, 2, 3]",
	},
	"without": {
		Detail:    "Drops matching values out of a list.",
		Signature: "sprig.without(list, ...values) list",
		Example:   "sprig.without([1, 2, 3], 2) == [1, 3]",
	},
	"mustWithout": {
		Detail:    "Drops matching values out of a list, or fails if it isn't a list.",
		Signature: "sprig.mustWithout(list, ...values) list",
		Example:   "sprig.mustWithout([1, 2, 3], 2) == [1, 3]",
	},
	"has": {
		Detail:    "Reports whether a list holds a value.",
		Signature: "sprig.has(value, list) bool",
		Example:   "sprig.has(2, [1, 2, 3]) == true",
	},
	"mustHas": {
		Detail:    "Reports whether a list holds a value, or fails if it isn't a list.",
		Signature: "sprig.mustHas(value, list) bool",
		Example:   "sprig.mustHas(2, [1, 2, 3]) == true",
	},
	"slice": {
		Detail:    "Takes a slice of a list between two positions.",
		Signature: "sprig.slice(list, start number, end number) list",
		Example:   "sprig.slice([1, 2, 3, 4, 5], 1, 3) == [2, 3]",
	},
	"mustSlice": {
		Detail:    "Takes a slice of a list between two positions, or fails if it isn't a list.",
		Signature: "sprig.mustSlice(list, start number, end number) list",
		Example:   "sprig.mustSlice([1, 2, 3, 4, 5], 1, 3) == [2, 3]",
	},
	"concat": {
		Detail:    "Joins lists end to end into one list.",
		Signature: "sprig.concat(list, ...lists) list",
		Example:   "sprig.concat([1, 2], [3, 4]) == [1, 2, 3, 4]",
	},
	"chunk": {
		Detail:    "Splits a list into chunks of a size.",
		Signature: "sprig.chunk(size number, list) list",
		Example:   "len(sprig.chunk(2, [1, 2, 3, 4, 5])) == 3 && sprig.chunk(2, [1, 2, 3, 4, 5])[0] == [1, 2]",
	},
	"mustChunk": {
		Detail:    "Splits a list into chunks of a size, or fails if it isn't a list.",
		Signature: "sprig.mustChunk(size number, list) list",
		Example:   "len(sprig.mustChunk(2, [1, 2, 3, 4, 5])) == 3 && sprig.mustChunk(2, [1, 2, 3, 4, 5])[0] == [1, 2]",
	},
	"dig": {
		Detail:    "Reads a nested value out of a dict by a path of keys, or gives a default if any key is missing.",
		Signature: "sprig.dig(key, ..., default, dict) any",
		Example:   "sprig.dig('a', 'b', 'nope', sprig.dict('a', sprig.dict('b', 'found'))) == 'found'",
	},

	// Dicts
	"get": {
		Detail:    "Reads a key from a dict, or gives an empty value if it's missing.",
		Signature: "sprig.get(dict, key text) any",
		Example:   "sprig.get(sprig.dict('a', 1), 'a') == 1",
	},
	"set": {
		Detail:    "Sets a key on a dict, giving the same dict back.",
		Signature: "sprig.set(dict, key text, value) dict",
		Example:   "sprig.set(sprig.dict('a', 1), 'b', 2)['b'] == 2",
	},
	"unset": {
		Detail:    "Removes a key from a dict, giving the same dict back.",
		Signature: "sprig.unset(dict, key text) dict",
		Example:   "sprig.hasKey(sprig.unset(sprig.dict('a', 1, 'b', 2), 'b'), 'b') == false",
	},
	"hasKey": {
		Detail:    "Reports whether a dict has a key.",
		Signature: "sprig.hasKey(dict, key text) bool",
		Example:   "sprig.hasKey(sprig.dict('a', 1), 'a') == true",
	},
	"pluck": {
		Detail:    "Reads one key from several dicts, giving a list of the values found.",
		Signature: "sprig.pluck(key text, dict, ...) list",
		Example:   "sprig.pluck('a', sprig.dict('a', 1), sprig.dict('a', 2)) == [1, 2]",
	},
	"keys": {
		Detail:    "Lists the keys of one or more dicts.",
		Signature: "sprig.keys(dict, ...) list",
		Example:   "len(sprig.keys(sprig.dict('a', 1, 'b', 2))) == 2 && 'a' in sprig.keys(sprig.dict('a', 1, 'b', 2))",
	},
	"pick": {
		Detail:    "Keeps only the named keys of a dict.",
		Signature: "sprig.pick(dict, ...keys) dict",
		Example:   "len(sprig.pick(sprig.dict('a', 1, 'b', 2), 'a')) == 1 && sprig.pick(sprig.dict('a', 1, 'b', 2), 'a')['a'] == 1",
	},
	"omit": {
		Detail:    "Drops the named keys from a dict.",
		Signature: "sprig.omit(dict, ...keys) dict",
		Example:   "len(sprig.omit(sprig.dict('a', 1, 'b', 2), 'a')) == 1 && sprig.omit(sprig.dict('a', 1, 'b', 2), 'a')['b'] == 2",
	},
	"dict": {
		Detail:    "Builds a dict out of alternating keys and values.",
		Signature: "sprig.dict(key text, value, ...) dict",
		Example:   "len(sprig.dict('a', 1, 'b', 2)) == 2 && sprig.dict('a', 1, 'b', 2)['a'] == 1",
	},
	"merge": {
		Detail:    "Copies keys from other dicts into the first one that aren't already set there.",
		Signature: "sprig.merge(dict, ...dicts) dict",
		Example:   "sprig.merge(sprig.dict('a', 1), sprig.dict('b', 2))['a'] == 1 && sprig.merge(sprig.dict('a', 1), sprig.dict('b', 2))['b'] == 2",
	},
	"mergeOverwrite": {
		Detail:    "Copies keys from other dicts into the first one, overwriting any that were already set.",
		Signature: "sprig.mergeOverwrite(dict, ...dicts) dict",
		Example:   "sprig.mergeOverwrite(sprig.dict('a', 1), sprig.dict('a', 2))['a'] == 2",
	},
	"mustMerge": {
		Detail:    "Copies keys from other dicts into the first one, or fails on a bad argument.",
		Signature: "sprig.mustMerge(dict, ...dicts) dict",
		Example:   "sprig.mustMerge(sprig.dict('a', 1), sprig.dict('b', 2))['b'] == 2",
	},
	"mustMergeOverwrite": {
		Detail:    "Copies keys from other dicts into the first one, overwriting existing keys, or fails on a bad argument.",
		Signature: "sprig.mustMergeOverwrite(dict, ...dicts) dict",
		Example:   "sprig.mustMergeOverwrite(sprig.dict('a', 1), sprig.dict('a', 2))['a'] == 2",
	},
	"values": {
		Detail:    "Lists the values of a dict.",
		Signature: "sprig.values(dict) list",
		Example:   "len(sprig.values(sprig.dict('a', 1, 'b', 2))) == 2 && 1 in sprig.values(sprig.dict('a', 1, 'b', 2))",
	},
	"deepCopy": {
		Detail:    "Makes an independent copy of a value.",
		Signature: "sprig.deepCopy(value) any",
		Example:   "sprig.deepCopy([1, 2, 3]) == [1, 2, 3]",
	},
	"mustDeepCopy": {
		Detail:    "Makes an independent copy of a value, or fails on a bad argument.",
		Signature: "sprig.mustDeepCopy(value) any",
		Example:   "sprig.mustDeepCopy([1, 2, 3]) == [1, 2, 3]",
	},

	// Defaults and flow control
	"default": {
		Detail:    "Gives a fallback when a value is empty.",
		Signature: "sprig.default(fallback, value) any",
		Example:   "sprig.default('fallback', '') == 'fallback'",
	},
	"empty": {
		Detail:    "Reports whether a value is the zero value for its type: '', 0, false, or an empty list or dict.",
		Signature: "sprig.empty(value) bool",
		Example:   "sprig.empty('') == true",
	},
	"coalesce": {
		Detail:    "Gives the first value that isn't empty.",
		Signature: "sprig.coalesce(value, ...) any",
		Example:   "sprig.coalesce('', 0, 'x') == 'x'",
	},
	"all": {
		Detail:    "Reports whether every value given is non-empty.",
		Signature: "sprig.all(value, ...) bool",
		Example:   "sprig.all('a', 'b') == true",
	},
	"any": {
		Detail:    "Reports whether any value given is non-empty.",
		Signature: "sprig.any(value, ...) bool",
		Example:   "sprig.any('', 'b') == true",
	},
	"ternary": {
		Detail:    "Picks one of two values based on a condition.",
		Signature: "sprig.ternary(whenTrue, whenFalse, condition bool) any",
		Example:   "sprig.ternary('yes', 'no', true) == 'yes'",
	},
	"fail": {
		Detail:    "Stops the expression with an error carrying your message. Always fails, on purpose.",
		Signature: "sprig.fail(message text) never returns",
		Example:   "sprig.fail('boom')",
	},

	// JSON
	"fromJson": {
		Detail:    "Reads JSON text into a value.",
		Signature: "sprig.fromJson(text) any",
		Example:   "sprig.fromJson('\"hi\"') == 'hi'",
	},
	"toJson": {
		Detail:    "Turns a value into JSON text.",
		Signature: "sprig.toJson(value) text",
		Example:   "sprig.fromJson(sprig.toJson('hi')) == 'hi'",
	},
	"toPrettyJson": {
		Detail:    "Turns a value into indented JSON text.",
		Signature: "sprig.toPrettyJson(value) text",
		Example:   "sprig.fromJson(sprig.toPrettyJson('hi')) == 'hi'",
	},
	"toRawJson": {
		Detail:    "Turns a value into JSON text, without escaping HTML characters like < and &.",
		Signature: "sprig.toRawJson(value) text",
		Example:   "sprig.fromJson(sprig.toRawJson('hi')) == 'hi'",
	},
	"mustFromJson": {
		Detail:    "Reads JSON text into a value, or fails if it isn't valid JSON.",
		Signature: "sprig.mustFromJson(text) any",
		Example:   "sprig.mustFromJson('\"hi\"') == 'hi'",
	},
	"mustToJson": {
		Detail:    "Turns a value into JSON text, or fails if it can't be.",
		Signature: "sprig.mustToJson(value) text",
		Example:   "sprig.mustFromJson(sprig.mustToJson('hi')) == 'hi'",
	},
	"mustToPrettyJson": {
		Detail:    "Turns a value into indented JSON text, or fails if it can't be.",
		Signature: "sprig.mustToPrettyJson(value) text",
		Example:   "sprig.mustFromJson(sprig.mustToPrettyJson('hi')) == 'hi'",
	},
	"mustToRawJson": {
		Detail:    "Turns a value into JSON text without HTML escaping, or fails if it can't be.",
		Signature: "sprig.mustToRawJson(value) text",
		Example:   "sprig.mustFromJson(sprig.mustToRawJson('hi')) == 'hi'",
	},

	// Reflection
	"typeOf": {
		Detail:    "Names the Go type of a value.",
		Signature: "sprig.typeOf(value) text",
		Example:   "sprig.typeOf('hi') == 'string'",
	},
	"typeIs": {
		Detail:    "Reports whether a value is a named Go type.",
		Signature: "sprig.typeIs(type text, value) bool",
		Example:   "sprig.typeIs('string', 'hi') == true",
	},
	"typeIsLike": {
		Detail:    "Same as typeIs, but also matches a pointer to that type.",
		Signature: "sprig.typeIsLike(type text, value) bool",
		Example:   "sprig.typeIsLike('string', 'hi') == true",
	},
	"kindOf": {
		Detail:    "Names the underlying kind of a value, such as string, slice or map.",
		Signature: "sprig.kindOf(value) text",
		Example:   "sprig.kindOf('hi') == 'string'",
	},
	"kindIs": {
		Detail:    "Reports whether a value has a named kind.",
		Signature: "sprig.kindIs(kind text, value) bool",
		Example:   "sprig.kindIs('string', 'hi') == true",
	},
	"deepEqual": {
		Detail:    "Reports whether two values are deeply equal, comparing lists and dicts field by field.",
		Signature: "sprig.deepEqual(a, b) bool",
		Example:   "sprig.deepEqual([1, 2], [1, 2]) == true",
	},

	// Paths
	"base": {
		Detail:    "Gives the last element of a slash-separated path.",
		Signature: "sprig.base(path text) text",
		Example:   "sprig.base('/foo/bar/baz.txt') == 'baz.txt'",
	},
	"dir": {
		Detail:    "Gives every element of a slash-separated path except the last.",
		Signature: "sprig.dir(path text) text",
		Example:   "sprig.dir('/foo/bar/baz.txt') == '/foo/bar'",
	},
	"clean": {
		Detail:    "Simplifies a slash-separated path, resolving . and .. and doubled slashes.",
		Signature: "sprig.clean(path text) text",
		Example:   "sprig.clean('/foo/../bar//baz') == '/bar/baz'",
	},
	"ext": {
		Detail:    "Gives the file extension of a slash-separated path, including the dot.",
		Signature: "sprig.ext(path text) text",
		Example:   "sprig.ext('/foo/bar.txt') == '.txt'",
	},
	"isAbs": {
		Detail:    "Reports whether a slash-separated path is absolute.",
		Signature: "sprig.isAbs(path text) bool",
		Example:   "sprig.isAbs('/foo/bar') == true",
	},
	"osBase": {
		Detail:    "Gives the last element of a path, using this server's path style.",
		Signature: "sprig.osBase(path text) text",
		Example:   "sprig.osBase('/foo/bar/baz.txt') == 'baz.txt'",
	},
	"osDir": {
		Detail:    "Gives every element of a path except the last, using this server's path style.",
		Signature: "sprig.osDir(path text) text",
		Example:   "sprig.osDir('/foo/bar/baz.txt') == '/foo/bar'",
	},
	"osClean": {
		Detail:    "Simplifies a path, using this server's path style.",
		Signature: "sprig.osClean(path text) text",
		Example:   "sprig.osClean('/foo/../bar//baz') == '/bar/baz'",
	},
	"osExt": {
		Detail:    "Gives the file extension of a path, using this server's path style.",
		Signature: "sprig.osExt(path text) text",
		Example:   "sprig.osExt('/foo/bar.txt') == '.txt'",
	},
	"osIsAbs": {
		Detail:    "Reports whether a path is absolute, using this server's path style.",
		Signature: "sprig.osIsAbs(path text) bool",
		Example:   "sprig.osIsAbs('/foo/bar') == true",
	},

	// URLs
	"urlParse": {
		Detail:    "Breaks a URL down into a dict of its parts.",
		Signature: "sprig.urlParse(url text) dict",
		Example:   "sprig.urlParse('https://dagweave.com/path?q=1')['host'] == 'dagweave.com'",
	},
	"urlJoin": {
		Detail:    "Builds a URL out of a dict of parts.",
		Signature: "sprig.urlJoin(dict) text",
		Example:   "sprig.urlJoin(sprig.dict('scheme', 'https', 'host', 'dagweave.com', 'path', '/x')) == 'https://dagweave.com/x'",
	},

	// SemVer
	"semver": {
		Detail:    "Parses a semantic version string.",
		Signature: "sprig.semver(version text) version",
		Example:   "sprig.semver('1.2.3').String() == '1.2.3'",
	},
	"semverCompare": {
		Detail:    "Reports whether a version satisfies a constraint, such as >=1.0.0.",
		Signature: "sprig.semverCompare(constraint text, version text) bool",
		Example:   "sprig.semverCompare('>=1.0.0', '1.2.3') == true",
	},

	// UUIDs
	"uuidv4": {
		Detail:    "Makes a random version 4 UUID.",
		Signature: "sprig.uuidv4() text",
		Example:   "len(sprig.uuidv4()) == 36",
	},

	// Regex
	"regexMatch": {
		Detail:    "Reports whether text matches a regular expression.",
		Signature: "sprig.regexMatch(pattern text, text) bool",
		Example:   "sprig.regexMatch('^[a-z]+$', 'abc') == true",
	},
	"mustRegexMatch": {
		Detail:    "Reports whether text matches a regular expression, or fails if the pattern is invalid.",
		Signature: "sprig.mustRegexMatch(pattern text, text) bool",
		Example:   "sprig.mustRegexMatch('^[a-z]+$', 'abc') == true",
	},
	"regexFindAll": {
		Detail:    "Finds every match of a regular expression in text, up to a limit (-1 for no limit).",
		Signature: "sprig.regexFindAll(pattern text, text, limit number) list",
		Example:   "sprig.regexFindAll('[0-9]+', 'a1 b22 c333', -1) == ['1', '22', '333']",
	},
	"mustRegexFindAll": {
		Detail:    "Finds every match of a regular expression, or fails if the pattern is invalid.",
		Signature: "sprig.mustRegexFindAll(pattern text, text, limit number) list",
		Example:   "sprig.mustRegexFindAll('[0-9]+', 'a1 b22 c333', -1) == ['1', '22', '333']",
	},
	"regexFind": {
		Detail:    "Finds the first match of a regular expression in text.",
		Signature: "sprig.regexFind(pattern text, text) text",
		Example:   "sprig.regexFind('[0-9]+', 'a123b') == '123'",
	},
	"mustRegexFind": {
		Detail:    "Finds the first match of a regular expression, or fails if the pattern is invalid.",
		Signature: "sprig.mustRegexFind(pattern text, text) text",
		Example:   "sprig.mustRegexFind('[0-9]+', 'a123b') == '123'",
	},
	"regexReplaceAll": {
		Detail:    "Replaces every match of a regular expression with a replacement, which may use $1 for groups.",
		Signature: "sprig.regexReplaceAll(pattern text, text, replacement text) text",
		Example:   "sprig.regexReplaceAll('[0-9]+', 'a123b456', 'X') == 'aXbX'",
	},
	"mustRegexReplaceAll": {
		Detail:    "Replaces every match of a regular expression, or fails if the pattern is invalid.",
		Signature: "sprig.mustRegexReplaceAll(pattern text, text, replacement text) text",
		Example:   "sprig.mustRegexReplaceAll('[0-9]+', 'a123b456', 'X') == 'aXbX'",
	},
	"regexReplaceAllLiteral": {
		Detail:    "Replaces every match of a regular expression with a replacement, taken literally rather than as $1-style groups.",
		Signature: "sprig.regexReplaceAllLiteral(pattern text, text, replacement text) text",
		Example:   "sprig.regexReplaceAllLiteral('([a-z]+)', 'abc', '$1$1') == '$1$1'",
	},
	"mustRegexReplaceAllLiteral": {
		Detail:    "Replaces every match with a literal replacement, or fails if the pattern is invalid.",
		Signature: "sprig.mustRegexReplaceAllLiteral(pattern text, text, replacement text) text",
		Example:   "sprig.mustRegexReplaceAllLiteral('([a-z]+)', 'abc', '$1$1') == '$1$1'",
	},
	"regexSplit": {
		Detail:    "Splits text at each match of a regular expression, up to a limit (-1 for no limit).",
		Signature: "sprig.regexSplit(pattern text, text, limit number) list",
		Example:   "sprig.regexSplit(' +', 'a  b   c', -1) == ['a', 'b', 'c']",
	},
	"mustRegexSplit": {
		Detail:    "Splits text at each match of a regular expression, or fails if the pattern is invalid.",
		Signature: "sprig.mustRegexSplit(pattern text, text, limit number) list",
		Example:   "sprig.mustRegexSplit(' +', 'a  b   c', -1) == ['a', 'b', 'c']",
	},
	"regexQuoteMeta": {
		Detail:    "Escapes the regular expression special characters in text, so it can be matched literally.",
		Signature: "sprig.regexQuoteMeta(text) text",
		Example:   "sprig.regexMatch(sprig.regexQuoteMeta('a.b*c'), 'a.b*c') == true",
	},

	// Dates
	"now": {
		Detail:    "Gives the current date and time.",
		Signature: "sprig.now() time",
		Example:   "sprig.now().Year() > 2000",
	},
	"ago": {
		Detail:    "Gives how long ago a date was, as text like 3h0m0s.",
		Signature: "sprig.ago(date) text",
		Example:   "len(sprig.ago(sprig.now())) > 0",
	},
	"date": {
		Detail:    "Formats a date using this server's local time zone.",
		Signature: "sprig.date(layout text, date) text",
		Example:   "len(sprig.date('2006-01-02', 1700000000)) == 10",
	},
	"dateInZone": {
		Detail:    "Formats a date in a named time zone.",
		Signature: "sprig.dateInZone(layout text, date, zone text) text",
		Example:   "sprig.dateInZone('2006-01-02', 1700000000, 'UTC') == '2023-11-14'",
	},
	"date_in_zone": {
		Detail:    "Formats a date in a named time zone. Same as dateInZone.",
		Signature: "sprig.date_in_zone(layout text, date, zone text) text",
		Example:   "sprig.date_in_zone('2006-01-02', 1700000000, 'UTC') == '2023-11-14'",
	},
	"htmlDate": {
		Detail:    "Formats a date as YYYY-MM-DD, using this server's local time zone.",
		Signature: "sprig.htmlDate(date) text",
		Example:   "len(sprig.htmlDate(1700000000)) == 10",
	},
	"htmlDateInZone": {
		Detail:    "Formats a date as YYYY-MM-DD in a named time zone.",
		Signature: "sprig.htmlDateInZone(date, zone text) text",
		Example:   "sprig.htmlDateInZone(1700000000, 'UTC') == '2023-11-14'",
	},
	"dateModify": {
		Detail:    "Adds a duration to a date.",
		Signature: "sprig.dateModify(duration text, date) date",
		Example:   "sprig.dateModify('1h', sprig.toDate('2006-01-02', '2024-01-01')).Hour() == 1",
	},
	"date_modify": {
		Detail:    "Adds a duration to a date. Same as dateModify.",
		Signature: "sprig.date_modify(duration text, date) date",
		Example:   "sprig.date_modify('1h', sprig.toDate('2006-01-02', '2024-01-01')).Hour() == 1",
	},
	"mustDateModify": {
		Detail:    "Adds a duration to a date, or fails if the duration doesn't parse.",
		Signature: "sprig.mustDateModify(duration text, date) date",
		Example:   "sprig.mustDateModify('2h', sprig.toDate('2006-01-02', '2024-01-01')).Hour() == 2",
	},
	"must_date_modify": {
		Detail:    "Adds a duration to a date, or fails if the duration doesn't parse. Same as mustDateModify.",
		Signature: "sprig.must_date_modify(duration text, date) date",
		Example:   "sprig.must_date_modify('2h', sprig.toDate('2006-01-02', '2024-01-01')).Hour() == 2",
	},
	"duration": {
		Detail:    "Turns a number of seconds into text like 5m0s.",
		Signature: "sprig.duration(seconds text) text",
		Example:   "sprig.duration('300') == '5m0s'",
	},
	"durationRound": {
		Detail:    "Rounds a duration down to its largest whole unit, like 9d.",
		Signature: "sprig.durationRound(duration text) text",
		Example:   "sprig.durationRound('220h') == '9d'",
	},
	"toDate": {
		Detail:    "Parses text into a date, using this server's local time zone.",
		Signature: "sprig.toDate(layout text, text) date",
		Example:   "sprig.toDate('2006-01-02', '2024-01-01').Year() == 2024",
	},
	"mustToDate": {
		Detail:    "Parses text into a date, or fails if it doesn't match the layout.",
		Signature: "sprig.mustToDate(layout text, text) date",
		Example:   "sprig.mustToDate('2006-01-02', '2024-01-01').Year() == 2024",
	},
	"unixEpoch": {
		Detail:    "Gives the Unix timestamp of a date, as text.",
		Signature: "sprig.unixEpoch(date) text",
		Example:   "int(sprig.unixEpoch(sprig.now())) > 1600000000",
	},

	// Crypto
	"bcrypt": {
		Detail:    "Hashes text with bcrypt.",
		Signature: "sprig.bcrypt(text) text",
		Example:   "sprig.bcrypt('pw') != ''",
	},
	"htpasswd": {
		Detail:    "Builds a username:bcrypt-hash line for a .htpasswd file.",
		Signature: "sprig.htpasswd(username text, password text) text",
		Example:   "len(sprig.htpasswd('ann', 'pw')) > 4",
	},
	"derivePassword": {
		Detail:    "Derives a Master Password style password for a site, the same way every time for the same inputs. Its counter argument needs a Go uint32, and no Sprig or expr function can produce one, so Argo can't actually call this from an expression.",
		Signature: "sprig.derivePassword(counter number, kind text, password text, user text, site text) text",
		Example:   "len(sprig.derivePassword(1, 'long', 'password', 'user', 'dagweave.com')) == 14",
	},
	"genPrivateKey": {
		Detail:    "Generates a new PEM-encoded private key, of a kind such as rsa, dsa, ecdsa or ed25519.",
		Signature: "sprig.genPrivateKey(kind text) text",
		Example:   "sprig.genPrivateKey('ecdsa') != ''",
	},
	"buildCustomCert": {
		Detail:    "Builds a certificate object from a base64-encoded certificate and key.",
		Signature: "sprig.buildCustomCert(b64cert text, b64key text) cert",
		Example:   "let ca = sprig.genCA('ci', 1); sprig.buildCustomCert(sprig.b64enc(ca.Cert), sprig.b64enc(ca.Key)).Cert != ''",
	},
	"genCA": {
		Detail:    "Generates a self-signed certificate authority.",
		Signature: "sprig.genCA(commonName text, daysValid number) cert",
		Example:   "sprig.genCA('ci', 1).Cert != ''",
	},
	"genCAWithKey": {
		Detail:    "Generates a self-signed certificate authority using a private key you already have.",
		Signature: "sprig.genCAWithKey(commonName text, daysValid number, privateKey text) cert",
		Example:   "sprig.genCAWithKey('ci', 1, sprig.genPrivateKey('ecdsa')).Cert != ''",
	},
	"genSelfSignedCert": {
		Detail:    "Generates a self-signed certificate.",
		Signature: "sprig.genSelfSignedCert(commonName text, ips list, dnsNames list, daysValid number) cert",
		Example:   "sprig.genSelfSignedCert('dagweave.com', [], [], 1).Cert != ''",
	},
	"genSelfSignedCertWithKey": {
		Detail:    "Generates a self-signed certificate using a private key you already have.",
		Signature: "sprig.genSelfSignedCertWithKey(commonName text, ips list, dnsNames list, daysValid number, privateKey text) cert",
		Example:   "sprig.genSelfSignedCertWithKey('dagweave.com', [], [], 1, sprig.genPrivateKey('ecdsa')).Cert != ''",
	},
	"genSignedCert": {
		Detail:    "Generates a certificate signed by a certificate authority.",
		Signature: "sprig.genSignedCert(commonName text, ips list, dnsNames list, daysValid number, ca cert) cert",
		Example:   "sprig.genSignedCert('dagweave.com', [], [], 1, sprig.genCA('ci', 1)).Cert != ''",
	},
	"genSignedCertWithKey": {
		Detail:    "Generates a certificate signed by a certificate authority, using a private key you already have.",
		Signature: "sprig.genSignedCertWithKey(commonName text, ips list, dnsNames list, daysValid number, ca cert, privateKey text) cert",
		Example:   "sprig.genSignedCertWithKey('dagweave.com', [], [], 1, sprig.genCA('ci', 1), sprig.genPrivateKey('ecdsa')).Cert != ''",
	},
	"encryptAES": {
		Detail:    "Encrypts text with AES, using a password as the key.",
		Signature: "sprig.encryptAES(password text, text) text",
		Example:   "sprig.decryptAES('s3cr3t!', sprig.encryptAES('s3cr3t!', 'hello')) == 'hello'",
	},
	"decryptAES": {
		Detail:    "Decrypts text that was encrypted with encryptAES and the same password.",
		Signature: "sprig.decryptAES(password text, text) text",
		Example:   "sprig.decryptAES('s3cr3t!', sprig.encryptAES('s3cr3t!', 'hello')) == 'hello'",
	},
	"randBytes": {
		Detail:    "Makes random bytes, base64-encoded.",
		Signature: "sprig.randBytes(count number) text",
		Example:   "len(sprig.b64dec(sprig.randBytes(8))) == 8",
	},

	// Network
	"getHostByName": {
		Detail:    "Looks up one IP address for a hostname.",
		Signature: "sprig.getHostByName(host text) text",
		Example:   "sprig.getHostByName('dagweave.com') != ''",
	},
}
