import { Ajv2020, type ErrorObject } from 'ajv/dist/2020.js';
import addFormats from 'ajv-formats';
import openapi from '../../openapi.json' with { type: 'json' };

const ajv = new Ajv2020({ strict: false, allErrors: true, coerceTypes: false });
addFormats.default(ajv);
ajv.addSchema(withNullInEnums(openapi), 'api');

/** The server takes null for a nullable enum, but its document leaves null out of the list. */
function withNullInEnums<T>(schema: T): T {
	if (Array.isArray(schema)) return schema.map(withNullInEnums) as T;
	if (typeof schema !== 'object' || schema === null) return schema;
	const copy = Object.fromEntries(Object.entries(schema).map(([key, value]) => [key, withNullInEnums(value)]));
	if (Array.isArray(copy['enum']) && Array.isArray(copy['type']) && copy['type'].includes('null'))
		copy['enum'] = [...copy['enum'], null];
	return copy as T;
}

/** Checks a value against a schema in openapi.json, given as a pointer. */
export function problems(pointer: string, value: unknown): ErrorObject[] {
	const check = ajv.getSchema(`api#${pointer}`) ?? ajv.compile({ $ref: `api#${pointer}` });
	return check(value) ? [] : (check.errors ?? []);
}

/** The server's validator words its messages like this. */
export function inServerWords(error: ErrorObject): { location: string; message: string } {
	const location = `body${error.instancePath.replace(/\/(\d+)/g, '[$1]').replaceAll('/', '.')}`;
	const limit = (error.params as { limit?: number }).limit;
	switch (error.keyword) {
		case 'required':
			return { location, message: `expected required property ${error.params['missingProperty']} to be present` };
		case 'additionalProperties':
			return { location: `${location}.${error.params['additionalProperty']}`, message: 'unexpected property' };
		case 'minLength':
			return { location, message: `expected length >= ${limit}` };
		case 'maxLength':
			return { location, message: `expected length <= ${limit}` };
		case 'minimum':
			return { location, message: `expected number >= ${limit}` };
		case 'maximum':
			return { location, message: `expected number <= ${limit}` };
		case 'minItems':
			return { location, message: `expected array length >= ${limit}` };
		case 'enum':
			return { location, message: `expected value to be one of "${(error.params['allowedValues'] as string[]).join(', ')}"` };
		case 'format':
			return {
				location,
				message:
					{
						email: "expected string to be RFC 5322 email: mail: missing '@' or angle-addr",
						uri: 'expected string to be RFC 3986 uri: invalid URI',
						'date-time': 'expected string to be RFC 3339 date-time'
					}[String(error.params['format'])] ?? 'is not valid'
			};
		case 'pattern':
			return { location, message: `expected string to match pattern ${error.params['pattern']}` };
		default:
			return { location, message: error.message ?? 'is not valid' };
	}
}
