'use strict';

// Replace this file with the user's business script; no scheduler dependency.
const [message, uppercase] = process.argv.slice(2);
console.log(uppercase === '1' ? message.toUpperCase() : message);
